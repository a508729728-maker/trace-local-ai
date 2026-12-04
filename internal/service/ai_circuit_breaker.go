package service

// isPluginChatBroken 检查插件 Chat 熔断器是否开启
// 半开状态验证：冷却期结束后不立即重置计数器，先发一次探测请求
// 探测成功 → 重置计数器；探测失败 → 立即重新熔断，避免反复横跳
// 2-16：组合通用熔断器 infra/health.CircuitBreaker，与语义搜索共用同一套实现
func (s *AIService) isPluginChatBroken() bool {
	if s.pluginChatCB == nil {
		return false
	}
	if s.pluginChatCB.IsBroken() {
		return true
	}
	// 冷却期结束，进入半开探测状态：不重置计数器，允许一次探测请求通过
	if s.pluginChatCB.FailureCount() >= pluginChatFailureThreshold {
		if s.logger != nil {
			s.logger.Info("[AI] Plugin chat circuit breaker cooldown ended, entering half-open probe state")
		}
	}
	return false
}

// recordPluginChatFailure 记录插件 Chat 失败
func (s *AIService) recordPluginChatFailure(err error) {
	if s.pluginChatCB == nil {
		return
	}
	count := s.pluginChatCB.FailureCount() + 1
	if tripped := s.pluginChatCB.RecordFailure(); tripped {
		// 达到阈值，首次触发熔断
		if s.logger != nil {
			s.logger.Warnf("[AI] Plugin chat circuit breaker OPEN (failures=%d/%d, cooldown=%v), last error: %v",
				count, pluginChatFailureThreshold, pluginChatCooldownDuration, err)
		}
	} else {
		if s.logger != nil {
			s.logger.Warnf("[AI] Plugin chat failure #%d (consecutive): error=%v", count, err)
		}
	}
}

// recordPluginChatSuccess 记录插件 Chat 成功，重置熔断器
func (s *AIService) recordPluginChatSuccess() {
	if s.pluginChatCB == nil {
		return
	}
	prev := s.pluginChatCB.FailureCount()
	wasBroken := s.pluginChatCB.RecordSuccess()
	if s.logger != nil && prev > 0 {
		if wasBroken {
			s.logger.Infof("[AI] Half-open probe succeeded, plugin chat circuit breaker recovered (was: %d failures)", prev)
		} else {
			s.logger.Infof("[AI] Plugin chat recovered, resetting circuit breaker (was: %d failures)", prev)
		}
	}
}
