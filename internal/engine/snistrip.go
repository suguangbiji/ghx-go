package engine

// TLS ClientHello 的 SNI 处理：
// 近期网络环境对 ClientHello 中的 github.com SNI 做了阻断（带 SNI 连接被重置），
// 而"无 SNI"直连 GitHub 服务器可以正常握手并返回真证书。
// 本文件提供从 ClientHello 中剥离 SNI extension 的能力，
// 转发时按测速结果选择"原样"或"剥离"后再发给上游。

// isClientHello 判断首包是否为 TLS ClientHello record
func isClientHello(buf []byte) bool {
	// record: type(0x16 handshake) + version(2) + length(2)
	if len(buf) < 6 || buf[0] != 0x16 {
		return false
	}
	// handshake header: type(0x01 client_hello) + length(3)
	if len(buf) < 9 || buf[5] != 0x01 {
		return false
	}
	recLen := int(buf[3])<<8 | int(buf[4])
	return len(buf) >= 5+recLen // record 是否已完整
}

// stripClientHelloSNI 从完整的 ClientHello record 中删除 server_name extension。
// 返回改写后的字节与是否发生了修改。删除后同步修正 handshake / extension / record 三处长度。
func stripClientHelloSNI(buf []byte) ([]byte, bool) {
	if !isClientHello(buf) {
		return buf, false
	}
	p := 9 // handshake body 起点（5 record 头 + 4 handshake 头）
	hsEnd := 9 + int(buf[6])<<16|int(buf[7])<<8|int(buf[8])

	// session_id
	if p+1 > hsEnd {
		return buf, false
	}
	p += 1 + int(buf[p])
	// cipher_suites
	if p+2 > hsEnd {
		return buf, false
	}
	p += 2 + int(buf[p])<<8 | int(buf[p+1])
	// compression_methods
	if p+1 > hsEnd {
		return buf, false
	}
	p += 1 + int(buf[p])
	// extensions 总长
	if p+2 > hsEnd {
		return buf, false // 没有 extensions：本来就没带 SNI
	}
	extTotal := int(buf[p])<<8 | int(buf[p+1])
	extStart := p + 2
	extEnd := extStart + extTotal
	if extEnd > hsEnd || extEnd > len(buf) {
		return buf, false
	}

	// 遍历找 server_name (0x0000)
	q := extStart
	sniStart, sniEnd := -1, -1
	for q+4 <= extEnd {
		etype := int(buf[q])<<8 | int(buf[q+1])
		elen := int(buf[q+2])<<8 | int(buf[q+3])
		if q+4+elen > extEnd {
			break
		}
		if etype == 0x0000 {
			sniStart, sniEnd = q, q+4+elen
			break
		}
		q += 4 + elen
	}
	if sniStart < 0 {
		return buf, false // 没带 SNI
	}

	// 删除 [sniStart, sniEnd) 并前移后续数据
	removed := sniEnd - sniStart
	out := make([]byte, 0, len(buf)-removed)
	out = append(out, buf[:sniStart]...)
	out = append(out, buf[sniEnd:]...)

	// 修正 extensions 长度
	newExtTotal := extTotal - removed
	out[p] = byte(newExtTotal >> 8)
	out[p+1] = byte(newExtTotal)
	// 修正 handshake 长度（位于 6..8）
	newHs := hsEnd - removed - 9
	out[6] = byte(newHs >> 16)
	out[7] = byte(newHs >> 8)
	out[8] = byte(newHs)
	// 修正 record 长度（位于 3..4）
	newRec := (int(out[3])<<8 | int(out[4])) - removed
	out[3] = byte(newRec >> 8)
	out[4] = byte(newRec)
	return out, true
}
