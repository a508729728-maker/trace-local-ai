package kernel

import "fmt"

// ====== 隐私政策授权（合规：适配微软商店 + 国内《个人信息保护法》） ======
//
// 授权分层：
//  1. 全局首次启动弹窗：同意 → 开闸并启动扫描/索引/插件；不同意 → 进入受限模式（不退出）。
//  2. AI / 插件商城分项 opt-in：首次使用该功能时单独授权。

// IsGlobalPrivacyConsented 是否已完成全局隐私政策同意（未同意时禁止一切联网/个人信息处理）
func (k *Kernel) IsGlobalPrivacyConsented() bool {
	if k.configService == nil {
		return false
	}
	return k.configService.GetPrivacyPolicyVersion() != ""
}

// IsFeatureConsented 分项授权是否已同意（feature: "ai"/"store"）
func (k *Kernel) IsFeatureConsented(feature string) bool {
	if k.configService == nil {
		return false
	}
	return k.configService.IsPrivacyFeatureConsented(feature)
}

// ConsentGlobalPrivacy 记录全局同意，并补做此前因未同意而跳过的联网初始化（商城配置）
func (k *Kernel) ConsentGlobalPrivacy(version string) error {
	if k.configService == nil {
		return fmt.Errorf("配置服务未初始化")
	}
	if err := k.configService.ConsentGlobalPrivacy(version); err != nil {
		return err
	}
	k.logger.Infof("[Privacy] Global consent granted (version=%s), applying pending network init", version)
	k.applyPendingNetworkInit()
	return nil
}

// ConsentPrivacyFeature 记录分项授权同意（feature: "ai"/"store"）
func (k *Kernel) ConsentPrivacyFeature(feature string) error {
	if k.configService == nil {
		return fmt.Errorf("配置服务未初始化")
	}
	if err := k.configService.ConsentPrivacyFeature(feature); err != nil {
		return err
	}
	k.logger.Infof("[Privacy] Feature consent granted: %s", feature)
	return nil
}

// ====== 启动闸门：同意后才启动隐私敏感后台任务 ======
//
// 生命周期：
//   - Initialize() 若检测到历史同意 → 直接 startPrivacySensitiveBackground()
//   - 未同意 → 挂起协程 awaitPrivacyConsent() 阻塞在 k.privacyGate 上；
//     前端调用 AcceptPrivacyAgreement() 时 openPrivacyGate() 唤醒。
//   - DeclinePrivacyAgreement() 只记状态、不开闸，因此扫描任务永不启动。

// AcceptPrivacyAgreement 前端用户点击「同意隐私政策」后调用：
// 记录同意 → 开闸唤醒等待协程 → 启动插件管理器 / 监控 / 扫描 / 索引。
func (k *Kernel) AcceptPrivacyAgreement(version string) error {
	if err := k.ConsentGlobalPrivacy(version); err != nil {
		return err
	}
	k.privacyDeclined.Store(false)
	k.openPrivacyGate()
	k.startPrivacySensitiveBackground()
	return nil
}

// DeclinePrivacyAgreement 前端用户点击「不同意」后调用：
// 仅标记拒绝状态（进入受限模式），不退出主程序、不开闸、不启动任何扫描任务。
func (k *Kernel) DeclinePrivacyAgreement() error {
	if k.configService == nil {
		return fmt.Errorf("配置服务未初始化")
	}
	if err := k.configService.MarkPrivacyDeclined(); err != nil {
		return err
	}
	k.privacyDeclined.Store(true)
	// 受限模式下没有任何扫描在跑：标记初始扫描已结束，避免前端长期停在"正在初始化索引"
	k.initialScanning.Store(false)
	k.initialScanDone.Store(true)
	k.logger.Info("[Privacy] consent declined: restricted mode, scanning/index/plugins stay suspended")
	return nil
}

// IsPrivacyDeclined 用户是否明确拒绝过全局隐私政策（受限模式）
func (k *Kernel) IsPrivacyDeclined() bool {
	if k.privacyDeclined.Load() {
		return true
	}
	if k.configService == nil {
		return false
	}
	return k.configService.IsPrivacyDeclined()
}

// IsPrivacyTaskAllowed 隐私敏感任务（文件扫描 / 索引 / 监控 / 插件加载）当前是否放行。
// 唯一的放行依据是「已完成全局隐私政策同意」。
func (k *Kernel) IsPrivacyTaskAllowed() bool {
	return k.IsGlobalPrivacyConsented()
}

// openPrivacyGate 关闭闸门 channel，唤醒阻塞在 awaitPrivacyConsent 的协程（幂等）。
func (k *Kernel) openPrivacyGate() {
	k.privacyGateOnce.Do(func() {
		close(k.privacyGate)
	})
}

// applyPendingNetworkInit 用户全局同意后，补做此前因未同意而跳过的联网初始化。
// 与 InitializeBackground 中的拦截逻辑保持一致（background.go）。
func (k *Kernel) applyPendingNetworkInit() {
	// 配置云端商城
	if k.pluginManager != nil {
		k.pluginManager.SetMarketplaceConfig(k.appConfigMgr.GetMarketplaceURL(), "")
		k.logger.Info("[Kernel] Marketplace configured after privacy consent")
	}
}
