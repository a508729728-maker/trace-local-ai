package service

import (
	"context"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

type DriveEvent struct {
	EventType    string
	DriveLetter  string
	VolumeSerial string
	VolumeName   string
	IsRemovable  bool
}

type DriveMonitor struct {
	logger       *utils.Logger
	volumeMap    map[string]string
	mu           sync.RWMutex
	isRunning    bool
	done         chan struct{}
	onEvent      func(event DriveEvent)
	indexService *IndexService
}

func NewDriveMonitor(logger *utils.Logger, indexService *IndexService) *DriveMonitor {
	return &DriveMonitor{
		logger:       logger,
		volumeMap:    make(map[string]string),
		done:         make(chan struct{}),
		indexService: indexService,
	}
}

func (dm *DriveMonitor) SetOnEvent(fn func(event DriveEvent)) {
	dm.onEvent = fn
}

func (dm *DriveMonitor) Start(ctx context.Context) error {
	dm.mu.Lock()
	if dm.isRunning {
		dm.mu.Unlock()
		return nil
	}
	dm.isRunning = true
	dm.mu.Unlock()

	dm.logger.Info("[DriveMonitor] Starting drive monitor...")

	dm.scanDrives()

	go dm.monitorLoop(ctx)

	return nil
}

func (dm *DriveMonitor) Stop(ctx context.Context) error {
	dm.mu.Lock()
	if !dm.isRunning {
		dm.mu.Unlock()
		return nil
	}
	dm.isRunning = false
	dm.mu.Unlock()

	select {
	case <-dm.done:
	case <-time.After(5 * time.Second):
	}

	dm.logger.Info("[DriveMonitor] Drive monitor stopped")
	return nil
}

func (dm *DriveMonitor) monitorLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			close(dm.done)
			return
		case <-ticker.C:
			dm.scanDrives()
		case <-dm.done:
			return
		}
	}
}

func (dm *DriveMonitor) scanDrives() {
	currentDrives := utils.GetAllDrives()
	currentVolumeMap := make(map[string]string)

	for _, drive := range currentDrives {
		if drive.VolumeSerial != "" {
			currentVolumeMap[drive.VolumeSerial] = drive.Letter
		}
	}

	dm.mu.Lock()
	defer dm.mu.Unlock()

	for serial, newDrive := range currentVolumeMap {
		if oldDrive, exists := dm.volumeMap[serial]; exists {
			if oldDrive != newDrive {
				dm.logger.Infof("[DriveMonitor] Drive remapped: %s -> %s (serial: %s)", oldDrive, newDrive, serial)
				dm.emitEvent(DriveEvent{
					EventType:    "remap",
					DriveLetter:  newDrive,
					VolumeSerial: serial,
					IsRemovable:  true,
				})
			}
		} else {
			var volumeName string
			var isRemovable bool
			for _, drive := range currentDrives {
				if drive.VolumeSerial == serial {
					volumeName = drive.VolumeName
					isRemovable = drive.IsRemovable
					break
				}
			}
			dm.logger.Infof("[DriveMonitor] Drive connected: %s (serial: %s, name: %s)", newDrive, serial, volumeName)
			dm.emitEvent(DriveEvent{
				EventType:    "connect",
				DriveLetter:  newDrive,
				VolumeSerial: serial,
				VolumeName:   volumeName,
				IsRemovable:  isRemovable,
			})
		}
	}

	for serial, oldDrive := range dm.volumeMap {
		if _, exists := currentVolumeMap[serial]; !exists {
			dm.logger.Infof("[DriveMonitor] Drive disconnected: %s (serial: %s)", oldDrive, serial)
			dm.emitEvent(DriveEvent{
				EventType:    "disconnect",
				DriveLetter:  oldDrive,
				VolumeSerial: serial,
				IsRemovable:  true,
			})
		}
	}

	dm.volumeMap = currentVolumeMap
}

func (dm *DriveMonitor) emitEvent(event DriveEvent) {
	if dm.onEvent != nil {
		dm.onEvent(event)
	}

	if event.EventType == "disconnect" && dm.indexService != nil {
		go dm.markStaleEntries(event.VolumeSerial)
	}

	if event.EventType == "connect" && dm.indexService != nil {
		go dm.revalidateEntries(event.VolumeSerial, event.DriveLetter)
	}
}

func (dm *DriveMonitor) GetVolumeMap() map[string]string {
	dm.mu.RLock()
	defer dm.mu.RUnlock()
	result := make(map[string]string)
	for k, v := range dm.volumeMap {
		result[k] = v
	}
	return result
}

func (dm *DriveMonitor) markStaleEntries(volumeSerial string) {
	dm.logger.Infof("[DriveMonitor] Marking stale entries for disconnected drive: %s", volumeSerial)
}

func (dm *DriveMonitor) revalidateEntries(volumeSerial string, newDrive string) {
	dm.logger.Infof("[DriveMonitor] Revalidating entries for connected drive: %s -> %s", volumeSerial, newDrive)
}
