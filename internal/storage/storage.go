package storage

import (
	"github.com/a508729728-maker/trace-local-ai/internal/database"
)

// DB 数据库指针类型别名
type DB = *database.DB

// Options 数据库选项别名
type Options = database.Options

// NewPebbleDB 创建 Pebble 数据库实例
func NewPebbleDB(path string) (DB, error) {
	return database.NewDB(path)
}
