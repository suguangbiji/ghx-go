export namespace engine {
	
	export class Settings {
	    mode: string;
	    dnsServers: string[];
	    maxCandidates: number;
	    measureConcurrency: number;
	    connectTimeout: number;
	    speedTimeout: number;
	    refreshInterval: number;
	    retryAttempts: number;
	    ipv6: string;
	    logLevel: string;
	    autostart: boolean;
	    restoreOnExit: boolean;
	    proxyPort: number;
	    startOnLaunch: boolean;
	    extraPorts: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Settings(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.mode = source["mode"];
	        this.dnsServers = source["dnsServers"];
	        this.maxCandidates = source["maxCandidates"];
	        this.measureConcurrency = source["measureConcurrency"];
	        this.connectTimeout = source["connectTimeout"];
	        this.speedTimeout = source["speedTimeout"];
	        this.refreshInterval = source["refreshInterval"];
	        this.retryAttempts = source["retryAttempts"];
	        this.ipv6 = source["ipv6"];
	        this.logLevel = source["logLevel"];
	        this.autostart = source["autostart"];
	        this.restoreOnExit = source["restoreOnExit"];
	        this.proxyPort = source["proxyPort"];
	        this.startOnLaunch = source["startOnLaunch"];
	        this.extraPorts = source["extraPorts"];
	    }
	}
	export class Status {
	    running: boolean;
	    mode: string;
	    startedAt: string;
	    uptimeSec: number;
	    conns: number;
	    active: number;
	    bytesUp: number;
	    bytesDown: number;
	    failures: number;
	    ports: Record<string, number>;
	    elevated: boolean;
	    canHosts: boolean;
	    progress: number[];
	    message: string;
	    hostsRows: resolver.Row[];
	    hostsBlock: boolean;
	    modeLabel: string;
	
	    static createFrom(source: any = {}) {
	        return new Status(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.running = source["running"];
	        this.mode = source["mode"];
	        this.startedAt = source["startedAt"];
	        this.uptimeSec = source["uptimeSec"];
	        this.conns = source["conns"];
	        this.active = source["active"];
	        this.bytesUp = source["bytesUp"];
	        this.bytesDown = source["bytesDown"];
	        this.failures = source["failures"];
	        this.ports = source["ports"];
	        this.elevated = source["elevated"];
	        this.canHosts = source["canHosts"];
	        this.progress = source["progress"];
	        this.message = source["message"];
	        this.hostsRows = this.convertValues(source["hostsRows"], resolver.Row);
	        this.hostsBlock = source["hostsBlock"];
	        this.modeLabel = source["modeLabel"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace logx {
	
	export class Entry {
	    time: string;
	    level: string;
	    text: string;
	    tag: string;
	
	    static createFrom(source: any = {}) {
	        return new Entry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.time = source["time"];
	        this.level = source["level"];
	        this.text = source["text"];
	        this.tag = source["tag"];
	    }
	}

}

export namespace resolver {
	
	export class Row {
	    host: string;
	    best: string;
	    latencyMs: number;
	    candidates: number;
	    state: string;
	    family: string;
	
	    static createFrom(source: any = {}) {
	        return new Row(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.host = source["host"];
	        this.best = source["best"];
	        this.latencyMs = source["latencyMs"];
	        this.candidates = source["candidates"];
	        this.state = source["state"];
	        this.family = source["family"];
	    }
	}

}

