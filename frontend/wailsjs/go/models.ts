export namespace app {
	
	export class BundleEstimate {
	    raw_bytes: number;
	    estimated_bytes: number;
	    file_count: number;
	    anonymous: boolean;
	    anon_limit_bytes: number;
	    over_anon_limit: boolean;
	    gray_zone: boolean;
	    has_plugin_logs: boolean;
	    truncated: boolean;
	    warn_message: string;
	
	    static createFrom(source: any = {}) {
	        return new BundleEstimate(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.raw_bytes = source["raw_bytes"];
	        this.estimated_bytes = source["estimated_bytes"];
	        this.file_count = source["file_count"];
	        this.anonymous = source["anonymous"];
	        this.anon_limit_bytes = source["anon_limit_bytes"];
	        this.over_anon_limit = source["over_anon_limit"];
	        this.gray_zone = source["gray_zone"];
	        this.has_plugin_logs = source["has_plugin_logs"];
	        this.truncated = source["truncated"];
	        this.warn_message = source["warn_message"];
	    }
	}
	export class EmbeddingSettingItem {
	    provider: string;
	    provider_name: string;
	    base_url: string;
	    model: string;
	    updated_at: string;
	    has_api_key: boolean;
	    api_key_masked: string;
	    configured: boolean;
	
	    static createFrom(source: any = {}) {
	        return new EmbeddingSettingItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.provider = source["provider"];
	        this.provider_name = source["provider_name"];
	        this.base_url = source["base_url"];
	        this.model = source["model"];
	        this.updated_at = source["updated_at"];
	        this.has_api_key = source["has_api_key"];
	        this.api_key_masked = source["api_key_masked"];
	        this.configured = source["configured"];
	    }
	}
	export class FAQDoc {
	    id: string;
	    name: string;
	    path: string;
	
	    static createFrom(source: any = {}) {
	        return new FAQDoc(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.path = source["path"];
	    }
	}
	export class FAQCategory {
	    id: string;
	    name: string;
	    docs: FAQDoc[];
	
	    static createFrom(source: any = {}) {
	        return new FAQCategory(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.docs = this.convertValues(source["docs"], FAQDoc);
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
	
	export class HomeAdItem {
	    id: number;
	    text: string;
	    link: string;
	
	    static createFrom(source: any = {}) {
	        return new HomeAdItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.text = source["text"];
	        this.link = source["link"];
	    }
	}
	export class HomeNoticeItem {
	    id: number;
	    content: string;
	    link: string;
	    display_platform: string;
	
	    static createFrom(source: any = {}) {
	        return new HomeNoticeItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.content = source["content"];
	        this.link = source["link"];
	        this.display_platform = source["display_platform"];
	    }
	}
	export class HomeOverviewData {
	    noticeBarEnabled: boolean;
	    notices: HomeNoticeItem[];
	    ads: HomeAdItem[];
	
	    static createFrom(source: any = {}) {
	        return new HomeOverviewData(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.noticeBarEnabled = source["noticeBarEnabled"];
	        this.notices = this.convertValues(source["notices"], HomeNoticeItem);
	        this.ads = this.convertValues(source["ads"], HomeAdItem);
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
	export class LLMAdvancedParams {
	    context_input: number;
	    context_output: number;
	    tool_rounds: number;
	    vision: string;
	    thinking: string;
	    temperature: string;
	    top_p: string;
	    top_k: string;
	
	    static createFrom(source: any = {}) {
	        return new LLMAdvancedParams(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.context_input = source["context_input"];
	        this.context_output = source["context_output"];
	        this.tool_rounds = source["tool_rounds"];
	        this.vision = source["vision"];
	        this.thinking = source["thinking"];
	        this.temperature = source["temperature"];
	        this.top_p = source["top_p"];
	        this.top_k = source["top_k"];
	    }
	}
	export class LLMSettingItem {
	    id: string;
	    name: string;
	    provider: string;
	    provider_name: string;
	    base_url: string;
	    model: string;
	    updated_at: string;
	    has_api_key: boolean;
	    api_key_masked: string;
	    is_default: boolean;
	    context_input: number;
	    context_output: number;
	    tool_rounds: number;
	    vision: string;
	    thinking: string;
	    temperature: string;
	    top_p: string;
	    top_k: string;
	
	    static createFrom(source: any = {}) {
	        return new LLMSettingItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.provider = source["provider"];
	        this.provider_name = source["provider_name"];
	        this.base_url = source["base_url"];
	        this.model = source["model"];
	        this.updated_at = source["updated_at"];
	        this.has_api_key = source["has_api_key"];
	        this.api_key_masked = source["api_key_masked"];
	        this.is_default = source["is_default"];
	        this.context_input = source["context_input"];
	        this.context_output = source["context_output"];
	        this.tool_rounds = source["tool_rounds"];
	        this.vision = source["vision"];
	        this.thinking = source["thinking"];
	        this.temperature = source["temperature"];
	        this.top_p = source["top_p"];
	        this.top_k = source["top_k"];
	    }
	}
	export class LogRejectedFile {
	    name: string;
	    reason: string;
	
	    static createFrom(source: any = {}) {
	        return new LogRejectedFile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.reason = source["reason"];
	    }
	}
	export class LogSource {
	    id: string;
	    log_type: string;
	    plugin_id: string;
	    plugin_name: string;
	    plugin_version: string;
	    file_name: string;
	    size_bytes: number;
	    mod_time: string;
	
	    static createFrom(source: any = {}) {
	        return new LogSource(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.log_type = source["log_type"];
	        this.plugin_id = source["plugin_id"];
	        this.plugin_name = source["plugin_name"];
	        this.plugin_version = source["plugin_version"];
	        this.file_name = source["file_name"];
	        this.size_bytes = source["size_bytes"];
	        this.mod_time = source["mod_time"];
	    }
	}
	export class LogSourceList {
	    main: LogSource[];
	    plugins: LogSource[];
	
	    static createFrom(source: any = {}) {
	        return new LogSourceList(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.main = this.convertValues(source["main"], LogSource);
	        this.plugins = this.convertValues(source["plugins"], LogSource);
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
	export class LogUploadRequest {
	    ids: string[];
	    since: string;
	    until: string;
	    levels: string[];
	    user_desc: string;
	    repro_steps: string;
	    contact: string;
	    collect_env: boolean;
	    locale: string;
	    screen: string;
	    network: string;
	
	    static createFrom(source: any = {}) {
	        return new LogUploadRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ids = source["ids"];
	        this.since = source["since"];
	        this.until = source["until"];
	        this.levels = source["levels"];
	        this.user_desc = source["user_desc"];
	        this.repro_steps = source["repro_steps"];
	        this.contact = source["contact"];
	        this.collect_env = source["collect_env"];
	        this.locale = source["locale"];
	        this.screen = source["screen"];
	        this.network = source["network"];
	    }
	}
	export class LogUploadResult {
	    upload_uid: string;
	    accepted_files: number;
	    rejected_files: LogRejectedFile[];
	    bundle_bytes: number;
	    truncated: boolean;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new LogUploadResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.upload_uid = source["upload_uid"];
	        this.accepted_files = source["accepted_files"];
	        this.rejected_files = this.convertValues(source["rejected_files"], LogRejectedFile);
	        this.bundle_bytes = source["bundle_bytes"];
	        this.truncated = source["truncated"];
	        this.message = source["message"];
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
	export class OCRSettingItem {
	    provider: string;
	    provider_name: string;
	    base_url: string;
	    model: string;
	    updated_at: string;
	    has_api_key: boolean;
	    api_key_masked: string;
	    configured: boolean;
	
	    static createFrom(source: any = {}) {
	        return new OCRSettingItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.provider = source["provider"];
	        this.provider_name = source["provider_name"];
	        this.base_url = source["base_url"];
	        this.model = source["model"];
	        this.updated_at = source["updated_at"];
	        this.has_api_key = source["has_api_key"];
	        this.api_key_masked = source["api_key_masked"];
	        this.configured = source["configured"];
	    }
	}
	export class PrivacyStatus {
	    global_consented: boolean;
	    ai_consented: boolean;
	    store_consented: boolean;
	    policy_version: string;
	    policy_url: string;
	    declined: boolean;
	    restricted: boolean;
	
	    static createFrom(source: any = {}) {
	        return new PrivacyStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.global_consented = source["global_consented"];
	        this.ai_consented = source["ai_consented"];
	        this.store_consented = source["store_consented"];
	        this.policy_version = source["policy_version"];
	        this.policy_url = source["policy_url"];
	        this.declined = source["declined"];
	        this.restricted = source["restricted"];
	    }
	}
	export class RerankSettingItem {
	    enabled: boolean;
	    provider: string;
	    provider_name: string;
	    base_url: string;
	    model: string;
	    top_n: number;
	    updated_at: string;
	    has_api_key: boolean;
	    api_key_masked: string;
	    configured: boolean;
	
	    static createFrom(source: any = {}) {
	        return new RerankSettingItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.enabled = source["enabled"];
	        this.provider = source["provider"];
	        this.provider_name = source["provider_name"];
	        this.base_url = source["base_url"];
	        this.model = source["model"];
	        this.top_n = source["top_n"];
	        this.updated_at = source["updated_at"];
	        this.has_api_key = source["has_api_key"];
	        this.api_key_masked = source["api_key_masked"];
	        this.configured = source["configured"];
	    }
	}
	export class StatusNotice {
	    id: string;
	    priority: number;
	    title: string;
	    message: string;
	    impact: string;
	    action: string;
	    actionLabel: string;
	    pluginId: string;
	    source: string;
	    updatedAt: number;
	
	    static createFrom(source: any = {}) {
	        return new StatusNotice(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.priority = source["priority"];
	        this.title = source["title"];
	        this.message = source["message"];
	        this.impact = source["impact"];
	        this.action = source["action"];
	        this.actionLabel = source["actionLabel"];
	        this.pluginId = source["pluginId"];
	        this.source = source["source"];
	        this.updatedAt = source["updatedAt"];
	    }
	}
	export class UpdateCheckResult {
	    has_update: boolean;
	    current_version: string;
	    latest_version: string;
	    download_url: string;
	    release_notes: string;
	    error_message?: string;
	
	    static createFrom(source: any = {}) {
	        return new UpdateCheckResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.has_update = source["has_update"];
	        this.current_version = source["current_version"];
	        this.latest_version = source["latest_version"];
	        this.download_url = source["download_url"];
	        this.release_notes = source["release_notes"];
	        this.error_message = source["error_message"];
	    }
	}
	export class UpdateProgress {
	    phase: string;
	    downloaded: number;
	    total: number;
	    percent: number;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new UpdateProgress(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.phase = source["phase"];
	        this.downloaded = source["downloaded"];
	        this.total = source["total"];
	        this.percent = source["percent"];
	        this.message = source["message"];
	    }
	}
	export class VectorPreIndexInfo {
	    total_files: number;
	    has_speed_baseline: boolean;
	    speed_per_min: number;
	    estimated_seconds: number;
	
	    static createFrom(source: any = {}) {
	        return new VectorPreIndexInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.total_files = source["total_files"];
	        this.has_speed_baseline = source["has_speed_baseline"];
	        this.speed_per_min = source["speed_per_min"];
	        this.estimated_seconds = source["estimated_seconds"];
	    }
	}

}

export namespace config {
	
	export class EmbeddingProviderInfo {
	    id: string;
	    name: string;
	    base_url: string;
	    models: string[];
	    vl_models: string[];
	
	    static createFrom(source: any = {}) {
	        return new EmbeddingProviderInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.base_url = source["base_url"];
	        this.models = source["models"];
	        this.vl_models = source["vl_models"];
	    }
	}
	export class LLMProviderInfo {
	    id: string;
	    name: string;
	    base_url: string;
	    models: string[];
	
	    static createFrom(source: any = {}) {
	        return new LLMProviderInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.base_url = source["base_url"];
	        this.models = source["models"];
	    }
	}
	export class OCRProviderInfo {
	    id: string;
	    name: string;
	    base_url: string;
	    models: string[];
	
	    static createFrom(source: any = {}) {
	        return new OCRProviderInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.base_url = source["base_url"];
	        this.models = source["models"];
	    }
	}
	export class RerankProviderInfo {
	    id: string;
	    name: string;
	    base_url: string;
	    models: string[];
	
	    static createFrom(source: any = {}) {
	        return new RerankProviderInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.base_url = source["base_url"];
	        this.models = source["models"];
	    }
	}

}

export namespace data {
	
	export class LegacySource {
	    plugin_id: string;
	    label: string;
	    path: string;
	    state: string;
	    legacy_rows: number;
	    main_rows: number;
	    missing: number;
	    note: string;
	
	    static createFrom(source: any = {}) {
	        return new LegacySource(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.plugin_id = source["plugin_id"];
	        this.label = source["label"];
	        this.path = source["path"];
	        this.state = source["state"];
	        this.legacy_rows = source["legacy_rows"];
	        this.main_rows = source["main_rows"];
	        this.missing = source["missing"];
	        this.note = source["note"];
	    }
	}
	export class IndexHealth {
	    plugin_id: string;
	    expected: number;
	    indexed: number;
	    missing: number;
	    extra: number;
	
	    static createFrom(source: any = {}) {
	        return new IndexHealth(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.plugin_id = source["plugin_id"];
	        this.expected = source["expected"];
	        this.indexed = source["indexed"];
	        this.missing = source["missing"];
	        this.extra = source["extra"];
	    }
	}
	export class AuditReport {
	    generated_at: string;
	    db_path: string;
	    db_bytes: number;
	    index_health: IndexHealth[];
	    sources: LegacySource[];
	    warnings: string[];
	
	    static createFrom(source: any = {}) {
	        return new AuditReport(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.generated_at = source["generated_at"];
	        this.db_path = source["db_path"];
	        this.db_bytes = source["db_bytes"];
	        this.index_health = this.convertValues(source["index_health"], IndexHealth);
	        this.sources = this.convertValues(source["sources"], LegacySource);
	        this.warnings = source["warnings"];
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
	
	
	export class PendingRestore {
	    snapshot: string;
	    scheduled_at: string;
	
	    static createFrom(source: any = {}) {
	        return new PendingRestore(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.snapshot = source["snapshot"];
	        this.scheduled_at = source["scheduled_at"];
	    }
	}
	export class SnapshotInfo {
	    name: string;
	    path: string;
	    size: number;
	    created_at: string;
	
	    static createFrom(source: any = {}) {
	        return new SnapshotInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.path = source["path"];
	        this.size = source["size"];
	        this.created_at = source["created_at"];
	    }
	}

}

export namespace model {
	
	export class BriefingGroup {
	    label: string;
	    count: number;
	
	    static createFrom(source: any = {}) {
	        return new BriefingGroup(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.label = source["label"];
	        this.count = source["count"];
	    }
	}
	export class Briefing {
	    generated_at: number;
	    date: string;
	    monitoring: boolean;
	    has_data: boolean;
	    today_created: number;
	    today_modified: number;
	    today_deleted: number;
	    yester_created: number;
	    yester_modified: number;
	    yester_deleted: number;
	    dirs: BriefingGroup[];
	    exts: BriefingGroup[];
	
	    static createFrom(source: any = {}) {
	        return new Briefing(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.generated_at = source["generated_at"];
	        this.date = source["date"];
	        this.monitoring = source["monitoring"];
	        this.has_data = source["has_data"];
	        this.today_created = source["today_created"];
	        this.today_modified = source["today_modified"];
	        this.today_deleted = source["today_deleted"];
	        this.yester_created = source["yester_created"];
	        this.yester_modified = source["yester_modified"];
	        this.yester_deleted = source["yester_deleted"];
	        this.dirs = this.convertValues(source["dirs"], BriefingGroup);
	        this.exts = this.convertValues(source["exts"], BriefingGroup);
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
	
	export class ChatMessage {
	    role: string;
	    content: string;
	
	    static createFrom(source: any = {}) {
	        return new ChatMessage(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.role = source["role"];
	        this.content = source["content"];
	    }
	}
	export class ChatRequest {
	    messages: ChatMessage[];
	
	    static createFrom(source: any = {}) {
	        return new ChatRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.messages = this.convertValues(source["messages"], ChatMessage);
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
	export class IndexRequest {
	    scope: string;
	    path: string;
	    strategy: string;
	    timeout?: number;
	    foreground?: boolean;
	    resume?: Record<string, string>;
	
	    static createFrom(source: any = {}) {
	        return new IndexRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.scope = source["scope"];
	        this.path = source["path"];
	        this.strategy = source["strategy"];
	        this.timeout = source["timeout"];
	        this.foreground = source["foreground"];
	        this.resume = source["resume"];
	    }
	}
	export class IndexStatus {
	    is_built: boolean;
	    total_files: number;
	    sorted_words_count: number;
	    file_id_to_path_count: number;
	    rebuild_status: string;
	    last_rebuild_time: string;
	    progress: number;
	    current_file: string;
	    error_message: string;
	    version: number;
	    min_compatible_version: number;
	    // Go type: time
	    last_rebuild: any;
	    vector_status: string;
	    vector_count: number;
	    vector_text_count: number;
	    vector_image_count: number;
	    vector_media_count: number;
	    vector_total: number;
	    vector_status_error: string;
	    vector_phase: string;
	    vector_batch_no: number;
	    vector_total_batches: number;
	    vector_remaining_files: number;
	    vector_speed_per_min: number;
	    vector_eta_seconds: number;
	    vector_started_at_ms: number;
	    vector_basic_ready: boolean;
	    vector_basic_ready_at: number;
	    pushed_sites: number;
	
	    static createFrom(source: any = {}) {
	        return new IndexStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.is_built = source["is_built"];
	        this.total_files = source["total_files"];
	        this.sorted_words_count = source["sorted_words_count"];
	        this.file_id_to_path_count = source["file_id_to_path_count"];
	        this.rebuild_status = source["rebuild_status"];
	        this.last_rebuild_time = source["last_rebuild_time"];
	        this.progress = source["progress"];
	        this.current_file = source["current_file"];
	        this.error_message = source["error_message"];
	        this.version = source["version"];
	        this.min_compatible_version = source["min_compatible_version"];
	        this.last_rebuild = this.convertValues(source["last_rebuild"], null);
	        this.vector_status = source["vector_status"];
	        this.vector_count = source["vector_count"];
	        this.vector_text_count = source["vector_text_count"];
	        this.vector_image_count = source["vector_image_count"];
	        this.vector_media_count = source["vector_media_count"];
	        this.vector_total = source["vector_total"];
	        this.vector_status_error = source["vector_status_error"];
	        this.vector_phase = source["vector_phase"];
	        this.vector_batch_no = source["vector_batch_no"];
	        this.vector_total_batches = source["vector_total_batches"];
	        this.vector_remaining_files = source["vector_remaining_files"];
	        this.vector_speed_per_min = source["vector_speed_per_min"];
	        this.vector_eta_seconds = source["vector_eta_seconds"];
	        this.vector_started_at_ms = source["vector_started_at_ms"];
	        this.vector_basic_ready = source["vector_basic_ready"];
	        this.vector_basic_ready_at = source["vector_basic_ready_at"];
	        this.pushed_sites = source["pushed_sites"];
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
	export class MediaSearchRequest {
	    query: string;
	    media_type: string;
	    top_k: number;
	    limit: number;
	    offset: number;
	
	    static createFrom(source: any = {}) {
	        return new MediaSearchRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.query = source["query"];
	        this.media_type = source["media_type"];
	        this.top_k = source["top_k"];
	        this.limit = source["limit"];
	        this.offset = source["offset"];
	    }
	}
	export class NotificationAction {
	    type: string;
	    target?: string;
	    label?: string;
	
	    static createFrom(source: any = {}) {
	        return new NotificationAction(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.type = source["type"];
	        this.target = source["target"];
	        this.label = source["label"];
	    }
	}
	export class Notification {
	    id: string;
	    kind?: string;
	    source: string;
	    category: string;
	    priority: number;
	    lifecycle: string;
	    event_key?: string;
	    group_key?: string;
	    title: string;
	    content: string;
	    link?: string;
	    action?: NotificationAction;
	    progress?: number;
	    occurrences?: number;
	    level?: string;
	    created_at: number;
	    updated_at?: number;
	    read: boolean;
	    read_at?: number;
	    scheduled_at?: number;
	    expires_at?: number;
	    status?: string;
	
	    static createFrom(source: any = {}) {
	        return new Notification(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.kind = source["kind"];
	        this.source = source["source"];
	        this.category = source["category"];
	        this.priority = source["priority"];
	        this.lifecycle = source["lifecycle"];
	        this.event_key = source["event_key"];
	        this.group_key = source["group_key"];
	        this.title = source["title"];
	        this.content = source["content"];
	        this.link = source["link"];
	        this.action = this.convertValues(source["action"], NotificationAction);
	        this.progress = source["progress"];
	        this.occurrences = source["occurrences"];
	        this.level = source["level"];
	        this.created_at = source["created_at"];
	        this.updated_at = source["updated_at"];
	        this.read = source["read"];
	        this.read_at = source["read_at"];
	        this.scheduled_at = source["scheduled_at"];
	        this.expires_at = source["expires_at"];
	        this.status = source["status"];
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
	
	export class QuietHoursSettings {
	    enabled: boolean;
	    start: string;
	    end: string;
	    allow_strong: boolean;
	
	    static createFrom(source: any = {}) {
	        return new QuietHoursSettings(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.enabled = source["enabled"];
	        this.start = source["start"];
	        this.end = source["end"];
	        this.allow_strong = source["allow_strong"];
	    }
	}
	export class NotifySettings {
	    initialized: boolean;
	    master_enabled: boolean;
	    native_enabled: boolean;
	    source_switches: Record<string, boolean>;
	    quiet_hours: QuietHoursSettings;
	    progress_enabled: boolean;
	    daily_cap_per_plugin: number;
	
	    static createFrom(source: any = {}) {
	        return new NotifySettings(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.initialized = source["initialized"];
	        this.master_enabled = source["master_enabled"];
	        this.native_enabled = source["native_enabled"];
	        this.source_switches = source["source_switches"];
	        this.quiet_hours = this.convertValues(source["quiet_hours"], QuietHoursSettings);
	        this.progress_enabled = source["progress_enabled"];
	        this.daily_cap_per_plugin = source["daily_cap_per_plugin"];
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
	export class PreviewData {
	    can_preview: boolean;
	    category: string;
	    mime_type: string;
	    content: string;
	    name: string;
	    size: number;
	    error?: string;
	    text_lines?: number;
	    media_base_dir?: string;
	
	    static createFrom(source: any = {}) {
	        return new PreviewData(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.can_preview = source["can_preview"];
	        this.category = source["category"];
	        this.mime_type = source["mime_type"];
	        this.content = source["content"];
	        this.name = source["name"];
	        this.size = source["size"];
	        this.error = source["error"];
	        this.text_lines = source["text_lines"];
	        this.media_base_dir = source["media_base_dir"];
	    }
	}
	
	export class Response {
	    code: number;
	    msg: string;
	    data: any;
	    took: number;
	
	    static createFrom(source: any = {}) {
	        return new Response(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.code = source["code"];
	        this.msg = source["msg"];
	        this.data = source["data"];
	        this.took = source["took"];
	    }
	}
	export class ResultBiasConfig {
	    enabled: boolean;
	    quick_close_ms: number;
	
	    static createFrom(source: any = {}) {
	        return new ResultBiasConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.enabled = source["enabled"];
	        this.quick_close_ms = source["quick_close_ms"];
	    }
	}
	export class SearchEventRequest {
	    query: string;
	    action: string;
	    file_key?: string;
	    rank?: number;
	    prev_query?: string;
	
	    static createFrom(source: any = {}) {
	        return new SearchEventRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.query = source["query"];
	        this.action = source["action"];
	        this.file_key = source["file_key"];
	        this.rank = source["rank"];
	        this.prev_query = source["prev_query"];
	    }
	}
	export class SearchFeedbackRequest {
	    query: string;
	    modality: string;
	    action: string;
	
	    static createFrom(source: any = {}) {
	        return new SearchFeedbackRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.query = source["query"];
	        this.modality = source["modality"];
	        this.action = source["action"];
	    }
	}
	export class SearchFilters {
	    file_types?: string[];
	    min_size?: number;
	    max_size?: number;
	    date_from?: number;
	    date_to?: number;
	    drives?: string[];
	
	    static createFrom(source: any = {}) {
	        return new SearchFilters(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.file_types = source["file_types"];
	        this.min_size = source["min_size"];
	        this.max_size = source["max_size"];
	        this.date_from = source["date_from"];
	        this.date_to = source["date_to"];
	        this.drives = source["drives"];
	    }
	}
	export class SearchItem {
	    type: string;
	    provider?: string;
	    title: string;
	    subtitle?: string;
	    icon?: string;
	    action: string;
	    payload: string;
	    preview_path?: string;
	    score?: number;
	
	    static createFrom(source: any = {}) {
	        return new SearchItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.type = source["type"];
	        this.provider = source["provider"];
	        this.title = source["title"];
	        this.subtitle = source["subtitle"];
	        this.icon = source["icon"];
	        this.action = source["action"];
	        this.payload = source["payload"];
	        this.preview_path = source["preview_path"];
	        this.score = source["score"];
	    }
	}
	export class SearchRequest {
	    query: string;
	    filters: SearchFilters;
	    sort_by: string;
	    sort_order: string;
	    limit: number;
	    offset: number;
	    timeout?: number;
	    trace_id?: string;
	
	    static createFrom(source: any = {}) {
	        return new SearchRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.query = source["query"];
	        this.filters = this.convertValues(source["filters"], SearchFilters);
	        this.sort_by = source["sort_by"];
	        this.sort_order = source["sort_order"];
	        this.limit = source["limit"];
	        this.offset = source["offset"];
	        this.timeout = source["timeout"];
	        this.trace_id = source["trace_id"];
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
	export class WikiSinkDuplicate {
	    kbId: string;
	    docId: string;
	    title: string;
	    score: number;
	
	    static createFrom(source: any = {}) {
	        return new WikiSinkDuplicate(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.kbId = source["kbId"];
	        this.docId = source["docId"];
	        this.title = source["title"];
	        this.score = source["score"];
	    }
	}
	export class WikiSinkRequest {
	    title: string;
	    content: string;
	    kbId: string;
	    mode: string;
	    docId: string;
	
	    static createFrom(source: any = {}) {
	        return new WikiSinkRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.title = source["title"];
	        this.content = source["content"];
	        this.kbId = source["kbId"];
	        this.mode = source["mode"];
	        this.docId = source["docId"];
	    }
	}
	export class WikiSinkResult {
	    status: string;
	    kbId: string;
	    kbName: string;
	    docId: string;
	    title: string;
	    score: number;
	    existing?: WikiSinkDuplicate;
	
	    static createFrom(source: any = {}) {
	        return new WikiSinkResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.status = source["status"];
	        this.kbId = source["kbId"];
	        this.kbName = source["kbName"];
	        this.docId = source["docId"];
	        this.title = source["title"];
	        this.score = source["score"];
	        this.existing = this.convertValues(source["existing"], WikiSinkDuplicate);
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

export namespace plugin {
	
	export class AppWindowConfig {
	    width: number;
	    height: number;
	    min_width: number;
	    min_height: number;
	    resizable: boolean;
	    always_on_top: boolean;
	
	    static createFrom(source: any = {}) {
	        return new AppWindowConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.width = source["width"];
	        this.height = source["height"];
	        this.min_width = source["min_width"];
	        this.min_height = source["min_height"];
	        this.resizable = source["resizable"];
	        this.always_on_top = source["always_on_top"];
	    }
	}
	export class AppPluginInfo {
	    id: string;
	    name: string;
	    version: string;
	    description: string;
	    category: string;
	    icon: string;
	    enabled: boolean;
	    running: boolean;
	    resident: boolean;
	    auto_start: boolean;
	    window?: AppWindowConfig;
	
	    static createFrom(source: any = {}) {
	        return new AppPluginInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.version = source["version"];
	        this.description = source["description"];
	        this.category = source["category"];
	        this.icon = source["icon"];
	        this.enabled = source["enabled"];
	        this.running = source["running"];
	        this.resident = source["resident"];
	        this.auto_start = source["auto_start"];
	        this.window = this.convertValues(source["window"], AppWindowConfig);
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
	
	export class PluginInfo {
	    id: string;
	    internal_id?: string;
	    name: string;
	    version: string;
	    description: string;
	    author: string;
	    category: string;
	    dependencies: string[];
	    ui_component: string;
	    binary: string;
	    enabled: boolean;
	    alias_of?: string;
	    variant?: string;
	    ui_mode: string;
	    auto_start: boolean;
	    default_resident: boolean;
	    window?: AppWindowConfig;
	    icon?: string;
	
	    static createFrom(source: any = {}) {
	        return new PluginInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.internal_id = source["internal_id"];
	        this.name = source["name"];
	        this.version = source["version"];
	        this.description = source["description"];
	        this.author = source["author"];
	        this.category = source["category"];
	        this.dependencies = source["dependencies"];
	        this.ui_component = source["ui_component"];
	        this.binary = source["binary"];
	        this.enabled = source["enabled"];
	        this.alias_of = source["alias_of"];
	        this.variant = source["variant"];
	        this.ui_mode = source["ui_mode"];
	        this.auto_start = source["auto_start"];
	        this.default_resident = source["default_resident"];
	        this.window = this.convertValues(source["window"], AppWindowConfig);
	        this.icon = source["icon"];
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
	export class PluginEntryDTO {
	    Plugin: any;
	    Info?: PluginInfo;
	    State: number;
	    Config: Record<string, any>;
	
	    static createFrom(source: any = {}) {
	        return new PluginEntryDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.Plugin = source["Plugin"];
	        this.Info = this.convertValues(source["Info"], PluginInfo);
	        this.State = source["State"];
	        this.Config = source["Config"];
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
	
	export class RetiredDataInfo {
	    dir: string;
	    plugin_id: string;
	    retired_at: string;
	    items: string[];
	
	    static createFrom(source: any = {}) {
	        return new RetiredDataInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.dir = source["dir"];
	        this.plugin_id = source["plugin_id"];
	        this.retired_at = source["retired_at"];
	        this.items = source["items"];
	    }
	}
	export class StoreItem {
	    id: string;
	    name: string;
	    version: string;
	    latest_version?: string;
	    description: string;
	    author: string;
	    category: string;
	    icon: string;
	    icon_url?: string;
	    size_mb: number;
	    is_builtin: boolean;
	    installed: boolean;
	    ui_component?: string;
	    alias_of?: string;
	    dependencies?: string[];
	    price_type?: string;
	    price?: number;
	    original_price?: number;
	    install_count?: number;
	    is_top?: boolean;
	    is_official?: boolean;
	    is_recommend?: boolean;
	    is_hot?: boolean;
	    is_cloud?: boolean;
	    variant?: string;
	    variant_name?: string;
	    file_size?: number;
	    installed_variant?: string;
	    ui_mode?: string;
	    auto_start?: boolean;
	    default_resident?: boolean;
	    window?: AppWindowConfig;
	    icon_emoji?: string;
	
	    static createFrom(source: any = {}) {
	        return new StoreItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.version = source["version"];
	        this.latest_version = source["latest_version"];
	        this.description = source["description"];
	        this.author = source["author"];
	        this.category = source["category"];
	        this.icon = source["icon"];
	        this.icon_url = source["icon_url"];
	        this.size_mb = source["size_mb"];
	        this.is_builtin = source["is_builtin"];
	        this.installed = source["installed"];
	        this.ui_component = source["ui_component"];
	        this.alias_of = source["alias_of"];
	        this.dependencies = source["dependencies"];
	        this.price_type = source["price_type"];
	        this.price = source["price"];
	        this.original_price = source["original_price"];
	        this.install_count = source["install_count"];
	        this.is_top = source["is_top"];
	        this.is_official = source["is_official"];
	        this.is_recommend = source["is_recommend"];
	        this.is_hot = source["is_hot"];
	        this.is_cloud = source["is_cloud"];
	        this.variant = source["variant"];
	        this.variant_name = source["variant_name"];
	        this.file_size = source["file_size"];
	        this.installed_variant = source["installed_variant"];
	        this.ui_mode = source["ui_mode"];
	        this.auto_start = source["auto_start"];
	        this.default_resident = source["default_resident"];
	        this.window = this.convertValues(source["window"], AppWindowConfig);
	        this.icon_emoji = source["icon_emoji"];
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

export namespace service {
	
	export class WatcherLogEntry {
	    time: string;
	    event: string;
	    path: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new WatcherLogEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.time = source["time"];
	        this.event = source["event"];
	        this.path = source["path"];
	        this.message = source["message"];
	    }
	}

}

export namespace theme {
	
	export class ThemeConfig {
	    id: string;
	    name: string;
	    version: string;
	    description: string;
	    author: string;
	    preview: string;
	    layout?: string;
	    variables: Record<string, string>;
	
	    static createFrom(source: any = {}) {
	        return new ThemeConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.version = source["version"];
	        this.description = source["description"];
	        this.author = source["author"];
	        this.preview = source["preview"];
	        this.layout = source["layout"];
	        this.variables = source["variables"];
	    }
	}

}

