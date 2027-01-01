/* GHX 加速助手 - 前端交互 */
(function(){
  'use strict';
  const $ = id => document.getElementById(id);
  const be = window.go && window.go.main && window.go.main.App; // 绑定对象
  let meta = null, curSettings = null, logs = [], running = false;

  /* ---------- 工具 ---------- */
  function toast(msg){
    const t=$('toast'); t.textContent=msg; t.classList.add('show');
    clearTimeout(t._t); t._t=setTimeout(()=>t.classList.remove('show'),2200);
  }
  function fmtDur(s){
    s=Math.max(0,Math.floor(Number(s)||0));
    if(s<60) return s+' 秒';
    const h=Math.floor(s/3600), m=Math.floor(s%3600/60), ss=s%60;
    return (h?h+' 时 ':'')+(m?m+' 分 ':'')+ss+' 秒';
  }
  function fmtBytes(n){
    n=Number(n)||0;
    if(n<=0) return '0 B';
    const u=['B','KB','MB','GB','TB']; let i=0,f=n;
    while(f>=1024 && i<u.length-1){f/=1024;i++;}
    return f.toFixed(1)+' '+u[i];
  }
  function esc(s){return String(s).replace(/[&<>"]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]));}
  function call(promise, cb, err){
    if(!promise){return;}
    promise.then(cb).catch(e=>{ if(err) err(e); console.error(e); });
  }

  /* ---------- 导航 ---------- */
  document.querySelectorAll('.nav-item[data-page]').forEach(btn=>{
    btn.addEventListener('click',()=>{
      document.querySelectorAll('.nav-item').forEach(b=>b.classList.remove('active'));
      document.querySelectorAll('.page').forEach(p=>p.classList.remove('active'));
      btn.classList.add('active');
      $('page-'+btn.dataset.page).classList.add('active');
      if(btn.dataset.page==='routes') loadRoutes();
    });
  });

  /* ---------- 窗口控制 ---------- */
  // 标题栏拖动：按下时交给 Go 侧用 win32 接管（排除右侧按钮区）
  const titlebar = $('titlebar');
  if(titlebar){
    titlebar.addEventListener('mousedown',(e)=>{
      if(e.button!==0) return;                       // 仅左键
      if(e.target.closest('.titlebar-right')) return; // 按钮/徽章区不拖动
      if(be && be.DragWindow) be.DragWindow();
    });
  }
  $('btnMin').addEventListener('click',()=>window.runtime.WindowMinimise());
  $('btnClose').addEventListener('click',()=>call(be && be.Quit()));
  $('navAdmin').addEventListener('click',()=>{
    if(meta && meta.isElevated){toast('已经是以管理员身份运行');return;}
    if(confirm('以管理员身份重启程序？\n（接管 hosts 需要管理员权限）')){
      call(be && be.RestartAsAdmin());
    }
  });

  /* ---------- 一键加速 ---------- */
  $('btnToggle').addEventListener('click',()=>{
    if(!be) return;
    call(be.Toggle(), res=>{
      running = !!res;
      updateRunning(running);
      toast(running?'加速已启动':'加速已停止');
      setTimeout(refreshStatus,600);
    });
  });

  function updateRunning(on){
    running=on;
    const hero=document.querySelector('.hero-card');
    hero.classList.toggle('running',on);
    $('headDot').classList.toggle('on',on);
    $('headStatusText').textContent=on?'加速中':'未启动';
    $('heroTitle').textContent=on?'加速运行中':'一键加速';
    $('heroDesc').textContent=on?'正在为 GitHub 选择最快的线路': '点击开始，让 GitHub 走更快的线路';
    $('uptimeChip').textContent=on?'运行中':'未运行';
  }

  /* ---------- 状态刷新 ---------- */
  function renderStatus(st){
    if(!st) return;
    updateRunning(!!st.running);
    $('statConns').textContent=st.conns||0;
    $('statActive').textContent=st.active||0;
    $('statUp').textContent=fmtBytes(st.bytesUp);
    $('statDown').textContent=fmtBytes(st.bytesDown);
    // 用量信息：本次
    $('uNowReqs').textContent=st.conns||0;
    $('uNowTraffic').textContent=fmtBytes((st.bytesUp||0)+(st.bytesDown||0));
    $('uNowTime').textContent=fmtDur(st.uptimeSec||0);
    if(st.modeLabel) $('modeChip').textContent=st.modeLabel;
    if(st.running && st.uptimeSec!=null){
      const s=st.uptimeSec, h=Math.floor(s/3600), m=Math.floor(s%3600/60), ss=s%60;
      $('uptimeChip').textContent='已运行 '+(h?h+'时':'')+(m?m+'分':'')+ss+'秒';
    }
    // 测速进度
    const p=st.progress||[0,0];
    if(st.running && p[1]>0){
      const pct=Math.min(100,Math.round(p[0]/p[1]*100));
      $('progressBar').style.width=pct+'%';
      $('progressText').textContent=pct>=100?'测速完成':(p[0]+'/'+p[1]);
    } else if(!st.running){
      $('progressBar').style.width='0%'; $('progressText').textContent='待启动';
    }
    // 权限徽章
    const ab=$('adminBadge');
    if(st.elevated){ab.textContent='管理员';ab.classList.add('admin');}
    else{ab.textContent='普通模式';ab.classList.remove('admin');}
  }
  function refreshStatus(){ if(be) call(be.Status(),renderStatus); }
  /* 累计用量（usage.json，按天保留 30 天） */
  function refreshUsage(){
    if(!be || !be.Usage) return;
    call(be.Usage(),u=>{
      if(!u) return;
      $('uTotalReqs').textContent=u.conns||0;
      $('uTotalTraffic').textContent=fmtBytes((u.bytesUp||0)+(u.bytesDown||0));
      $('uTotalTime').textContent=fmtDur(u.uptimeSec||0);
    });
  }

  /* ---------- 日志 ---------- */
  function renderLog(e){
    logs.push(e);
    if(logs.length>300) logs.shift();
    appendLogLine(e);
  }
  function appendLogLine(e){
    const box=$('logBox');
    const div=document.createElement('div');
    div.className='log-line '+(e.level||'Info');
    div.innerHTML='<span class="t">'+esc(e.time||'')+'</span>'+
      '<span class="tag">['+esc(e.tag||'')+']</span>'+
      '<span class="msg">'+esc(e.text||'')+'</span>';
    box.appendChild(div);
    box.scrollTop=box.scrollHeight;
  }
  $('btnClearLog').addEventListener('click',()=>{$('logBox').innerHTML='';logs=[];});
  $('btnCopyLog').addEventListener('click',()=>{
    const text=logs.map(e=>(e.time||'')+' ['+(e.tag||'')+'] '+(e.text||'')).join('\n');
    if(be) call(be.CopyText(text),()=>toast('日志已复制'));
  });

  /* ---------- 优选线路 ---------- */
  function loadRoutes(){
    if(!be) return;
    call(be.Rows(),rows=>{
      const body=$('routeBody');
      if(!rows||!rows.length){
        body.innerHTML='<tr><td colspan="5" style="text-align:center;color:#96a0b8;padding:30px">启动加速后，这里会显示各域名的优选地址</td></tr>';
        $('routeTotal').textContent='0';$('routeReady').textContent='0';$('routePending').textContent='0';
        return;
      }
      let ready=0,pend=0;
      body.innerHTML=rows.map(r=>{
        let pill='state-idle',label=r.state||'待机';
        if(r.state==='ready'||r.state==='ok'){pill='state-ready';label='已优选';ready++;}
        else if(r.state==='measuring'||r.state==='pending'){pill='state-wait';label='测速中';pend++;}
        else if(!r.best){pend++;}
        const lat=r.latencyMs>0?(r.latencyMs+' ms'):'—';
        return '<tr><td class="host-cell">'+esc(r.host)+'</td>'+
          '<td class="ip-cell">'+(r.best?esc(r.best):'—')+'</td>'+
          '<td class="lat">'+(r.best?lat:'—')+'</td>'+
          '<td>'+(r.candidates||0)+'</td>'+
          '<td><span class="state-pill '+pill+'">'+esc(label)+'</span></td></tr>';
      }).join('');
      $('routeTotal').textContent=rows.length;
      $('routeReady').textContent=ready;
      $('routePending').textContent=pend;
    });
  }
  $('btnRefreshRoutes').addEventListener('click',()=>{loadRoutes();toast('已刷新');});

  /* ---------- 切换线路 ---------- */
  function switchLine(){
    if(!be) return;
    call(be.SwitchLine(), r=>{
      if(r && r.ok){
        toast(r.message || '已切换线路');
        setTimeout(loadRoutes, 1500);
        setTimeout(refreshStatus, 600);
      } else {
        toast((r && r.message) || '切换线路失败');
      }
    });
  }
  $('btnSwitchLine').addEventListener('click', switchLine);
  $('btnSwitchRoutes').addEventListener('click', switchLine);

  /* ---------- 设置面板 ---------- */
  function seg(name,opts,cur){
    return '<div class="seg" data-seg="'+name+'">'+opts.map(o=>
      '<button data-val="'+o.v+'" class="'+(String(cur)===String(o.v)?'on':'')+'">'+o.t+'</button>').join('')+'</div>';
  }
  function sw(name,on){return '<div class="switch '+(on?'on':'')+'" data-switch="'+name+'"></div>';}
  function renderSettings(s){
    curSettings=s;
    const dns=(s.dnsServers||[]).join('\n');
    $('settingsWrap').innerHTML=
      '<div class="set-group">'+
        '<div class="set-group-title">加速模式</div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">接管方式</div><div class="set-hint">hosts 接管效果最完整；系统代理无需管理员</div></div>'+
          '<div class="set-ctrl">'+seg('mode',[{v:'hosts',t:'hosts'},{v:'system',t:'系统代理'},{v:'proxy',t:'正向代理'}],s.mode)+'</div></div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">开机自动加速</div><div class="set-hint">启动程序后立即开始加速</div></div><div class="set-ctrl">'+sw('startOnLaunch',s.startOnLaunch)+'</div></div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">开机自启动</div><div class="set-hint">Windows 登录时自动运行本程序</div></div><div class="set-ctrl">'+sw('autostart',s.autostart)+'</div></div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">退出时还原</div><div class="set-hint">退出后把 hosts / 系统代理恢复原状</div></div><div class="set-ctrl">'+sw('restoreOnExit',s.restoreOnExit)+'</div></div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">接管附加端口</div><div class="set-hint">同时接管 80 / 22 / 9418 端口</div></div><div class="set-ctrl">'+sw('extraPorts',s.extraPorts)+'</div></div>'+
      '</div>'+
      '<div class="set-group">'+
        '<div class="set-group-title">测速与连接</div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">候选地址上限</div><div class="set-hint">每个域名最多保留几个候选 IP</div></div><div class="set-ctrl"><input type="number" data-num="maxCandidates" value="'+s.maxCandidates+'" min="2" max="32"></div></div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">并发测速数</div><div class="set-hint">同时测试的地址数量</div></div><div class="set-ctrl"><input type="number" data-num="measureConcurrency" value="'+s.measureConcurrency+'" min="1" max="64"></div></div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">连接超时（秒）</div></div><div class="set-ctrl"><input type="number" data-num="connectTimeout" value="'+s.connectTimeout+'" min="1" max="30" step="0.5"></div></div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">测速超时（秒）</div></div><div class="set-ctrl"><input type="number" data-num="speedTimeout" value="'+s.speedTimeout+'" min="1" max="30" step="0.5"></div></div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">刷新间隔（秒）</div><div class="set-hint">多久重新测速一次</div></div><div class="set-ctrl"><input type="number" data-num="refreshInterval" value="'+s.refreshInterval+'" min="10" max="600"></div></div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">失败重试次数</div></div><div class="set-ctrl"><input type="number" data-num="retryAttempts" value="'+s.retryAttempts+'" min="1" max="5"></div></div>'+
      '</div>'+
      '<div class="set-group">'+
        '<div class="set-group-title">网络与端口</div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">IPv6</div><div class="set-hint">网络不支持时会自动回退 IPv4</div></div><div class="set-ctrl">'+seg('ipv6',[{v:'auto',t:'自动'},{v:'on',t:'开启'},{v:'off',t:'关闭'}],s.ipv6)+'</div></div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">代理端口</div><div class="set-hint">系统代理 / 正向代理模式使用</div></div><div class="set-ctrl"><input type="number" data-num="proxyPort" value="'+s.proxyPort+'" min="1024" max="65000"></div></div>'+
      '</div>'+
      '<div class="set-group">'+
        '<div class="set-group-title">其他</div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">日志级别</div></div><div class="set-ctrl"><select data-sel="logLevel">'+
          ['Trace','Debug','Info','Warn','Error'].map(l=>'<option '+(s.logLevel===l?'selected':'')+'>'+l+'</option>').join('')+'</select></div></div>'+
        '<div class="set-row"><div class="set-info"><div class="set-label">数据目录</div><div class="set-hint">设置与日志保存在这里</div></div><div class="set-ctrl"><button class="mini-btn" id="btnOpenData">打开</button></div></div>'+
      '</div>'+
      '<div class="set-group full">'+
        '<div class="set-group-title">DNS 解析服务</div>'+
        '<div class="set-row" style="align-items:flex-start"><div class="set-info" style="padding-top:6px"><div class="set-label">解析服务器</div><div class="set-hint">每行一个，支持 DoH(https://) 与 UDP IP。用于查到未被污染的地址</div></div>'+
          '<div class="set-ctrl"><textarea rows="4" data-text="dnsServers">'+esc(dns)+'</textarea></div></div>'+
      '</div>';

    // 事件绑定
    $('settingsWrap').querySelectorAll('.switch').forEach(el=>{
      el.addEventListener('click',()=>el.classList.toggle('on'));
    });
    $('settingsWrap').querySelectorAll('.seg button').forEach(b=>{
      b.addEventListener('click',()=>{
        const segEl=b.parentElement;
        segEl.querySelectorAll('button').forEach(x=>x.classList.remove('on'));
        b.classList.add('on');
      });
    });
    $('btnOpenData').addEventListener('click',()=>call(be && be.OpenDataDir()));
  }

  function collectSettings(){
    const s=Object.assign({},curSettings);
    const q=sel=>$('settingsWrap').querySelector(sel);
    // 开关
    $('settingsWrap').querySelectorAll('[data-switch]').forEach(el=>{
      s[el.dataset.switch]=el.classList.contains('on');
    });
    // 分段
    $('settingsWrap').querySelectorAll('[data-seg]').forEach(el=>{
      const on=el.querySelector('button.on');
      if(on) s[el.dataset.seg]=on.dataset.val;
    });
    // 数字
    $('settingsWrap').querySelectorAll('[data-num]').forEach(el=>{
      s[el.dataset.num]=Number(el.value);
    });
    // 下拉
    const sel=q('[data-sel="logLevel"]'); if(sel) s.logLevel=sel.value;
    // 文本
    const ta=q('[data-text="dnsServers"]'); if(ta) s.dnsServers=ta.value.split('\n').map(x=>x.trim()).filter(Boolean);
    return s;
  }
  $('btnSaveSettings').addEventListener('click',()=>{
    if(!be) return;
    const s=collectSettings();
    call(be.SaveSettings(s),()=>{
      const h=$('saveHint'); h.textContent='✓ 已保存'; h.classList.add('show');
      setTimeout(()=>h.classList.remove('show'),2000);
      toast('设置已保存');
      refreshStatus();
    });
  });

  /* ---------- 关于 ---------- */
  function renderAbout(){
    if(!meta) return;
    $('verBadge').textContent='v'+meta.version;
    $('aboutAppName').textContent=meta.appName;
    $('aboutVersion').textContent='v'+meta.version+' · '+meta.edition;
    $('aboutUpstreamName').textContent=meta.upstreamName;
    $('aboutRepo').textContent=meta.upstreamRepo;
    $('aboutAuthor').textContent=meta.upstreamAuthor;
    $('aboutLicense').textContent=meta.license;
    $('envBox').textContent=
      '软件版本：v'+meta.version+'（'+meta.edition+'）\n'+
      '运行环境：'+meta.os+'\n'+
      'Go 版本：'+meta.goVersion+'\n'+
      '数据目录：'+meta.dataDir+'\n'+
      '开源协议：'+meta.license;
  }
  $('btnCopyRepo').addEventListener('click',()=>{
    if(meta) call(be && be.CopyText(meta.upstreamRepo),()=>toast('原项目地址已复制'));
  });
  $('btnOpenRepo').addEventListener('click',()=>{
    if(meta) call(be && be.OpenURL(meta.upstreamRepo));
  });

  /* ---------- 事件订阅 ---------- */
  function bindEvents(){
    if(!window.runtime || !window.runtime.EventsOn) return;
    window.runtime.EventsOn('status',st=>renderStatus(st));
    window.runtime.EventsOn('log',e=>renderLog(e));
    window.runtime.EventsOn('error',msg=>toast('错误：'+msg));
  }

  /* ---------- 初始化 ---------- */
  async function init(){
    bindEvents();
    if(!be){
      toast('绑定未就绪，请在 Wails 窗口中运行');
      return;
    }
    try{
      meta=await be.GetMeta();
      meta.isElevated=await be.IsElevated();
      renderAbout();
      curSettings=await be.GetSettings();
      renderSettings(curSettings);
      const st=await be.Status(); renderStatus(st);
      const oldLogs=await be.Logs(120);
      $('logBox').innerHTML='';
      oldLogs.forEach(e=>{logs.push(e);appendLogLine(e);});
    }catch(e){console.error('init error',e);toast('初始化失败：'+e);}
    refreshUsage();
    setInterval(refreshUsage, 3000);
  }

  // Wails 就绪后初始化
  if(window.go && window.go.main && window.go.main.App){
    window.addEventListener('DOMContentLoaded',()=>setTimeout(init,50));
  } else {
    window.addEventListener('wails:ready',()=>setTimeout(init,50));
    setTimeout(()=>{ if(!meta) init(); },400);
  }
})();
