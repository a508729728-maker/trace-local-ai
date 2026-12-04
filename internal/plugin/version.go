package plugin

const (
	// VersionVectorPlugin 与分发包对齐（N-4）：release-test/plugins/vector/plugin.json
	// 0.3.28：内置 ffmpeg / whisper-cli / ggml-small 模型，音视频向量化开箱即用
	// 0.3.29：再内置 BGE 文本模型与 CLIP 图文模型，安装即具备本地文本/图片向量能力
	// 0.3.30：Markdown 定向重刷加失败原因日志与单文件 3 次上限（修复 0/8 死循环）；停机阶段 panic 兜底 exit 0
	// 0.3.31：全量重建接入 OCR（扫描版 PDF 首建不再落 filename_only）；知识库导入放行办公文档；提取层抽离 extract 包
	// 0.3.32：大文件流水线 P0——体积闸下沉分片入口、渐进索引 + 断点续跑游标、KB 分片上行 file_chunks
	// 0.3.33：动态切片参数、逻辑快照备份/恢复、LanceDB 历史版本自动清理、黑名单对齐
	// 0.3.34：LanceDB 依赖运行时自动升级——维护探测失败触发升级回调、dll 被锁 pending 延迟交换、升级防重入短路修复
	// 0.3.35：检索准确性与索引覆盖优化——相关性闸/覆盖体检/死信持久化/重建流水线看门狗
	// 0.3.36：多模态文字可检索——图片 OCR 入文本索引、视频关键帧 OCR（带时间点）、办公文档内嵌图片 OCR
	// 0.3.37：统一文件标签底座——办公/媒体规则自动打标 + 图片 CLIP 标签同步、右键「编辑标签」手动修正
	// 0.3.38：RAG 引用可信度——相关性阈值对齐 0.6、应答出口剥离越界 [来源N]（幽灵引用）、无文字层文档诚实说明
	// 0.3.39：FFI 结果指针改用 unsafe.Add 构造（消除 go vet unsafeptr 误报，行为等价）；宿主放行 skills.* 钩子前缀
	// 0.3.40：容灾探测滞回——连续失败/成功双阈值 + 推理模型探测超时放宽到 30s，修复候选健康态每分钟翻转
	// 0.3.41：EG2 开关状态/下载受理详细日志（远程诊断弹回与下载卡住）；loaded 未启动态 recreate 已验证不失败
	// 0.3.42：资源调度类配置运行中热改（power_mode/index_params/index_scope/hot_cold 拆除生命周期锁）；新增 chunks_backfill 切片正文回灌 hook（主库迁移自愈）
	// 0.3.43：extract 包新增结构化大纲提取（outline.go：PDF 页目录 / DOCX heading / PPTX 幻灯片标题，供主程序 AI 章节定位）；随 extract 共享源码同步重编
	// 0.3.44：RAG 检索 3s 硬预算 + rerank 连续失败熔断；索引多级优先队列（P0/P1/P2/P3）与云同步路径 2s 读超时；basic_ready 就绪信号；卸载默认保留数据 + lance 守卫修复
	// 0.3.45：依赖树收敛（文本唯一硬依赖，EG2/CLIP 缺失仅降级）；下载闸（已勾选 + confirm + 索引空闲）杜绝静默下载；运行锁/索引锁硬校验；Patrol 下载中放宽就绪；动态批次与动态滞留水位 + Reader 柔性背压；InferTuner 探测窗口后锁定参数
	// 0.3.46：废除重建令牌桶限速（推理利用率仅 29% 的吞吐死因，内存安全交档位机/落盘背压/批次预算三层接管）；CtxEmbedder 可选接口——context 取消穿透 ONNX 推理子批循环，Stop 2s 退出窗内稳定退出；InferTuner threads 试探下界钳制到核数一半（≥2），杜绝 threads=1 断崖降级试探
	// 0.3.47：大文件 PDF 逐页流式解析（StreamPDFChunks 逐页回调，废除 90s 整文件超时，千页 PDF 不再 OOM/超时）；PDF 断点续跑页级粒度（NextPage/NextChunkBase + resumePDFProgress）；死信文件 Reader 跳过 + 处理成功后 Remove；启动预热 warmupOnStart（后台预载向量缓存，摊平 AI 首问冷启动）
	// 0.3.48：EG2 状态矛盾根治——get_status 新增聚合状态 eg2_state（插件端统一判定，off 态绝不为 error）；off 态 eg2_dl_error 恒空（未启用组件的错误残留不外泄）；切 off 就地清错误；前端 eg2_state 优先 + off 短路兜底 + 插件未就绪中性横幅（全局故障不再投影成 EG2 异常）
	// 0.3.49：审计整改延伸——workerRegistry 单向门替代裸 rebuildWg（Stop 后新 worker 一律拒绝 + Start 前排空检查，根治 Wait 期间并发 Add 的 panic 隐患）；媒体管道三处循环边界补 ctx 中断（ASR 切片/场景帧/固定抽帧，Stop 延迟收敛到推理子批 ≈0.9s）；新增 hook 注册守护测试（81 事件总数断言 + 逐字快照，防拆包静默丢失）
	// 0.3.50：EG2 下载死锁修复——前端模型未下载时禁用启用开关，后端却要求 multimodal_mode=eg2 才允许下载，「先下载再启用」无路可走（点下载仅弹确认后无下文）。改为 off 态允许 confirm 预下载（只落文件不切 embedder），索引忙碌闸仅在启用态生效
	// 0.3.51：启动逻辑纠偏——缺模型不再硬失败置 error（会被主程序当故障反复重启/熔断，反而挡住配置页与下载入口）；统一降级运行，配置/下载/导入照常可用，模型就绪后热加载恢复
	// 0.3.52：自检错误码化、调优器零样本保护、启动复用 EG2 实例
	// 0.3.53：文本重建优先级兜底——deferred 不再消耗重试预算（真等而非假死）；textRebuildActive 覆盖整个文本重建生命周期，图片全量彻底让路，文本 done 后才后台异步启动；图片/音视频重建不阻塞文本搜索
	// 0.3.54：媒体索引口径收口——图片全量重建补非嵌入目录过滤（此前只判扩展名，.dsh 等软件目录示例图被送去 CLIP 反复解码失败）；testdata 测试夹具目录纳入黑名单
	// 0.3.55：长任务可观测性——图片全量重建进度节流日志（每 20 张或 2 分钟）+ get_status 透出 image_build_done/total；热区缓存冷启动加载搜索让路（分页间暂停）+ get_status 透出预热状态 hot_cache_*；worker 关闭宽限 2s→8s（每 2s 报等待进度）；HotCache 空操作日志降噪；图片落盘增量口径修复（count 取模在逐张重试后可能永久漏点）；flush 文案区分 batch end / shutdown
	// 0.3.56：差距收敛——图片完成汇总带失败归因（ok+failed=total，来源 empty_embedding/embed_failed/skipped_failcache，修复 141 进 130 出无解释）；冷启动专项（释放阈值 120s→900s 且叠加 busy 判定、分级释放按 LRU 保底 500 条、索引完成后空闲预热，实测释放 222 次/5h→预期 ≤10 次、冷启动 72.6s→预期 ≤5s）
	// 0.3.57：审计修复——热区缓存 capacity/busyProbe 改原子访问（消除 data race）；健康检查 /status /metrics 存储指针与 mode 锁内快照（interface 撕裂 panic）；LanceDB Close 前补一次落盘、关闭后写入丢弃告警
	// 0.3.58：SEC-006 收口——/status 仅保留 status/count/total/phase/uptime（错误原文与路径类诊断不再匿名下发）；/metrics 收敛为 code/status/image_count/timestamp；全部端点加 Host 回环白名单，阻断 DNS rebinding 读取
	// 0.3.59：BIZ-004——Start 置 started 后任一 worker 启动失败即回滚，宿主重试不再命中「假就绪」而永久缺失重建/热区/预热 worker
	// 0.3.60：NEST-001+DUP-001——健康服务 startHealthServer 561 行拆为 8 个 handler 方法；JSON 响应样板抽 writeJSON/writeErrJSON（31 处）
	// 0.3.61：SOLID-001/004+DUP-003/004+STYLE-001——文档扩展名注册表、mode 变体注册表、dropped 记账收口、原子落盘 helper
	VersionVectorPlugin = "0.3.61"

	// VersionHolomediaPlugin 全息媒体库插件版本
	// 0.1.9：删除事件实时同步 + 启动对账清理孤儿记录
	// 0.1.10：清理已删除媒体文件时输出绝对路径 + 具体原因（debug 明细），避免静默误杀
	// 0.1.11：入库前内容级过滤（感知哈希判重 / 低信息量图片 / 游戏贴图特征），媒体范围未就绪不再全量放行
	// 0.1.12：自身目录噪声排除（selfRoots：便携版解压到桌面/下载时不再误收自带壁纸/插件截图/缩略图缓存）；入库前过滤收口轮
	VersionHolomediaPlugin = "0.1.12"

	// VersionSkillsPlugin 技能管理插件版本
	// 0.1.0：技能仓库底座——SKILL.md 导入（文件夹/文件/zip/URL）、启用禁用卸载、正文读取
	// 0.1.1：技能管理面板浅色主题适配——按钮/输入框/消息条/开关改用全局设计令牌，修复深色背景+深色文字导致文字不可见
	VersionSkillsPlugin = "0.1.1"

	// VersionNotesPlugin 笔记插件版本（唯一版本源）：
	// internal/pickup/runtime.go 的 AppVersion 引用此常量；scripts/build-plugin.ps1 打包时读取并做一致性校验。
	// 0.8.10：批量管理（多选加库/移出/置顶/归档/删除/恢复）+ 知识库 doc_id 收口（修复移出后向量残留与二次推送重复文档）
	// 0.8.11：导出三格式——Markdown/HTML（单文件离线）/PDF（本机 Edge 无头直出）
	// 0.8.12：「导出全部」支持三格式（先选格式再选目录，逐篇进度与汇总）
	// 0.8.13：导出格式菜单改独立弹层（修复把按钮布局撑变形）
	// 0.8.14：审计收尾——管理接口 token 改恒定时间比较；同步回执 rev 回写失败不再静默；history.db 启用 WAL + busy_timeout 降低锁冲突
	// 0.8.15：批量管理修复——批量加库前置校验字段 authorized→available（此前恒判知识库不可用）；移出/删除/清空回收站对空 doc_id 历史笔记回退推导 notes-<id>，修复移出后向量残留
	// 0.8.16：导入扩展——支持 PDF/Word/Excel/PPT 等办公文档与整文件夹导入（复用 extract）；文件夹单次上限 500、前端分块导入与列表分批渲染，避免大批量导入卡死
	VersionNotesPlugin = "0.8.16"
)

// PluginSDKVersion 宿主（主程序）实现的插件 SDK 契约版本（P3-9c）。
// 插件在 plugin.json / 商城元数据中通过 min_sdk_version 声明所需宿主 SDK 最低版本，
// 主程序在下载/安装/升级前据此协商：插件要求高于宿主 SDK 时拒绝，防止不兼容的
// 二进制/钩子契约在旧宿主上运行。语义为 x.y.z，比较复用 compareAPIVersion。
const PluginSDKVersion = "1.0.0"
