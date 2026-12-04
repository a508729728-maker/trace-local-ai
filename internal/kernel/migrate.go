package kernel

import (
	"os"
	"path/filepath"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ====== 旧数据迁移 ======

func (k *Kernel) migrateOldData(newDataDir string) error {
	oldDataDirs := utils.GetOldDataDirectories()
	newDbPath := filepath.Join(newDataDir, "pebble.db")
	if _, err := os.Stat(newDbPath); err == nil {
		k.logger.Info("New database already exists, skipping migration")
		return nil
	}

	for _, oldDir := range oldDataDirs {
		if oldDir == newDataDir {
			continue
		}
		oldDbPath := filepath.Join(oldDir, "pebble.db")
		if _, err := os.Stat(oldDbPath); err == nil {
			k.logger.Infof("Found old database at %s, starting migration...", oldDbPath)
			if err := k.copyFile(oldDbPath, newDbPath); err != nil {
				k.logger.Errorf("Failed to copy database file: %v", err)
				continue
			}
			k.logger.Infof("Successfully migrated data from %s to %s", oldDir, newDataDir)
			migratedDir := oldDir + ".migrated"
			if err := os.Rename(oldDir, migratedDir); err != nil {
				k.logger.Warnf("Failed to rename old directory: %v", err)
			}
			k.logger.Info("Auto rebuilding index after migration...")
			if err := k.indexService.AutoRebuildIndex(); err != nil {
				k.logger.Warnf("Failed to auto rebuild index: %v", err)
			} else {
				k.logger.Info("Auto rebuild index completed")
			}
			return nil
		}
	}
	k.logger.Info("No old data found, skipping migration")
	return nil
}

func (k *Kernel) copyFile(src, dst string) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	dstFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer dstFile.Close()

	buf := make([]byte, 1024*1024)
	for {
		n, err := srcFile.Read(buf)
		if err != nil {
			break
		}
		if n == 0 {
			break
		}
		if _, err := dstFile.Write(buf[:n]); err != nil {
			return err
		}
	}
	return nil
}
