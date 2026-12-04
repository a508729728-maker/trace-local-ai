package app

import (
	"context"
	"fmt"

	"github.com/a508729728-maker/trace-local-ai/internal/data"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/notification"
)

// maintenanceNotifier 通知上报端口（notification.Service 实现）。
// 用最小接口隔离，避免维护域直接依赖通知中心实现细节。
type maintenanceNotifier interface {
	Push(ctx context.Context, req notification.PushRequest) (model.Notification, error)
}

// DataMaintenanceService 插件数据主库维护域服务（P4 精简版）。
// 只提供体检 / 快照 / 回滚 / 搜索投影重建，不参与业务写入路径（写入口仍是 data.Service）。
type DataMaintenanceService struct {
	m        *data.Maintenance
	notifier maintenanceNotifier
}

// NewDataMaintenanceService 构造维护服务；m 为空时各方法返回可读错误。
func NewDataMaintenanceService(m *data.Maintenance, notifier maintenanceNotifier) *DataMaintenanceService {
	return &DataMaintenanceService{m: m, notifier: notifier}
}

func (s *DataMaintenanceService) maintenance() (*data.Maintenance, error) {
	if s == nil || s.m == nil {
		return nil, fmt.Errorf("插件数据服务未初始化")
	}
	return s.m, nil
}

// notify 上报维护域事件；通知失败不影响主流程。
func (s *DataMaintenanceService) notify(req notification.PushRequest) {
	if s == nil || s.notifier == nil {
		return
	}
	_, _ = s.notifier.Push(context.Background(), req)
}

// AuditStorage 生成存储体检报告（遗留库覆盖情况 + 搜索投影对账），只读。
func (s *DataMaintenanceService) AuditStorage() (data.AuditReport, error) {
	m, err := s.maintenance()
	if err != nil {
		return data.AuditReport{}, err
	}
	return m.Audit()
}

// CreateStorageSnapshot 生成 app.db 一致性快照，返回快照信息。
func (s *DataMaintenanceService) CreateStorageSnapshot() (data.SnapshotInfo, error) {
	m, err := s.maintenance()
	if err != nil {
		return data.SnapshotInfo{}, err
	}
	info, err := m.CreateSnapshot()
	if err != nil {
		s.notify(notification.PushRequest{
			Source:   notification.SourceSystem,
			EventKey: notification.EventMaintenanceFailed,
			Title:    "存储快照创建失败",
			Content:  err.Error(),
			Link:     "settings.index",
		})
		return data.SnapshotInfo{}, err
	}
	s.notify(notification.PushRequest{
		Source:   notification.SourceSystem,
		EventKey: notification.EventBackupCompleted,
		Title:    "存储快照已创建",
		Content:  fmt.Sprintf("快照 %s 已生成，可在设置-索引中管理。", info.Name),
		Link:     "settings.index",
	})
	return info, nil
}

// ListStorageSnapshots 列出历史快照（新→旧）。
func (s *DataMaintenanceService) ListStorageSnapshots() ([]data.SnapshotInfo, error) {
	m, err := s.maintenance()
	if err != nil {
		return nil, err
	}
	return m.ListSnapshots()
}

// ScheduleStorageRestore 排队一次回滚，下次启动时生效。
func (s *DataMaintenanceService) ScheduleStorageRestore(name string) error {
	m, err := s.maintenance()
	if err != nil {
		return err
	}
	if err := m.ScheduleRestore(name); err != nil {
		s.notify(notification.PushRequest{
			Source:   notification.SourceSystem,
			EventKey: notification.EventMaintenanceFailed,
			Title:    "存储回滚排队失败",
			Content:  err.Error(),
			Link:     "settings.index",
		})
		return err
	}
	s.notify(notification.PushRequest{
		Source:   notification.SourceSystem,
		EventKey: notification.EventBackupPendingReboot,
		Title:    "存储回滚已排队",
		Content:  fmt.Sprintf("快照 %s 将在下次启动时恢复，请重启应用。", name),
		Link:     "settings.index",
	})
	return nil
}

// CancelStorageRestore 取消已排队的回滚。
func (s *DataMaintenanceService) CancelStorageRestore() error {
	m, err := s.maintenance()
	if err != nil {
		return err
	}
	return m.CancelPendingRestore()
}

// PendingStorageRestore 查询排队中的回滚任务；无任务时返回 nil。
func (s *DataMaintenanceService) PendingStorageRestore() (*data.PendingRestore, error) {
	m, err := s.maintenance()
	if err != nil {
		return nil, err
	}
	return m.PendingRestore()
}

// RebuildStorageSearchIndex 按业务表全量重建插件搜索投影，返回写入条数。
func (s *DataMaintenanceService) RebuildStorageSearchIndex() (int, error) {
	m, err := s.maintenance()
	if err != nil {
		return 0, err
	}
	count, err := m.RebuildSearchProjection()
	if err != nil {
		s.notify(notification.PushRequest{
			Source:   notification.SourceSystem,
			EventKey: notification.EventMaintenanceFailed,
			Title:    "搜索投影重建失败",
			Content:  err.Error(),
			Link:     "settings.index",
		})
		return 0, err
	}
	return count, nil
}
