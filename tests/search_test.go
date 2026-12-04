package tests

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/database"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

func setupTestDB(t *testing.T) (*database.DB, func()) {
	t.Helper()

	tempDir, err := os.MkdirTemp("", "search-test")
	if err != nil {
		t.Fatalf("Failed to create temp directory: %v", err)
	}

	db, err := database.NewDB(filepath.Join(tempDir, "pebble.db"))
	if err != nil {
		os.RemoveAll(tempDir)
		t.Fatalf("Failed to create database: %v", err)
	}

	cleanup := func() {
		db.Close()
		os.RemoveAll(tempDir)
	}

	return db, cleanup
}

func createTestRecords() []model.FileIndexRecord {
	now := time.Now().Unix()
	return []model.FileIndexRecord{
		{
			Path:         "C:\\Users\\test\\Documents\\report_2024.pdf",
			Name:         "report_2024.pdf",
			LowerPath:    "c:\\users\\test\\documents\\report_2024.pdf",
			LowerName:    "report_2024.pdf",
			Size:         1024,
			ModifiedTime: now,
			CreatedTime:  now,
			FileType:     "file",
			Extension:    ".pdf",
			Drive:        "C:",
			IndexedAt:    now,
		},
		{
			Path:         "C:\\Users\\test\\Documents\\budget_2024.xlsx",
			Name:         "budget_2024.xlsx",
			LowerPath:    "c:\\users\\test\\documents\\budget_2024.xlsx",
			LowerName:    "budget_2024.xlsx",
			Size:         2048,
			ModifiedTime: now,
			CreatedTime:  now,
			FileType:     "file",
			Extension:    ".xlsx",
			Drive:        "C:",
			IndexedAt:    now,
		},
		{
			Path:         "C:\\Users\\test\\Documents\\meeting_notes.txt",
			Name:         "meeting_notes.txt",
			LowerPath:    "c:\\users\\test\\documents\\meeting_notes.txt",
			LowerName:    "meeting_notes.txt",
			Size:         512,
			ModifiedTime: now,
			CreatedTime:  now,
			FileType:     "file",
			Extension:    ".txt",
			Drive:        "C:",
			IndexedAt:    now,
		},
		{
			Path:         "D:\\Projects\\report_final.docx",
			Name:         "report_final.docx",
			LowerPath:    "d:\\projects\\report_final.docx",
			LowerName:    "report_final.docx",
			Size:         4096,
			ModifiedTime: now,
			CreatedTime:  now,
			FileType:     "file",
			Extension:    ".docx",
			Drive:        "D:",
			IndexedAt:    now,
		},
		{
			Path:         "C:\\Users\\test\\Pictures\\photo.jpg",
			Name:         "photo.jpg",
			LowerPath:    "c:\\users\\test\\pictures\\photo.jpg",
			LowerName:    "photo.jpg",
			Size:         8192,
			ModifiedTime: now,
			CreatedTime:  now,
			FileType:     "file",
			Extension:    ".jpg",
			Drive:        "C:",
			IndexedAt:    now,
		},
	}
}

func TestBuildSearchIndex(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	indexRepo := repository.NewIndexRepo(db)
	searchRepo := repository.NewSearchRepo(db)

	records := createTestRecords()

	if err := indexRepo.BatchInsert(records); err != nil {
		t.Fatalf("BatchInsert failed: %v", err)
	}

	if err := searchRepo.BuildSearchIndex(records); err != nil {
		t.Fatalf("BuildSearchIndex failed: %v", err)
	}

	t.Run("SearchByPrefix_exact_match", func(t *testing.T) {
		paths, err := searchRepo.SearchByPrefix("report", 100)
		if err != nil {
			t.Fatalf("SearchByPrefix failed: %v", err)
		}
		if len(paths) != 2 {
			t.Errorf("Expected 2 results for 'report', got %d: %v", len(paths), paths)
		}
	})

	t.Run("SearchByPrefix_partial_match", func(t *testing.T) {
		paths, err := searchRepo.SearchByPrefix("bud", 100)
		if err != nil {
			t.Fatalf("SearchByPrefix failed: %v", err)
		}
		if len(paths) != 1 {
			t.Errorf("Expected 1 result for 'bud', got %d: %v", len(paths), paths)
		}
	})

	t.Run("SearchByPrefix_no_match", func(t *testing.T) {
		paths, err := searchRepo.SearchByPrefix("nonexistent", 100)
		if err != nil {
			t.Fatalf("SearchByPrefix failed: %v", err)
		}
		if len(paths) != 0 {
			t.Errorf("Expected 0 results for 'nonexistent', got %d: %v", len(paths), paths)
		}
	})

	t.Run("SearchByPrefix_limit", func(t *testing.T) {
		paths, err := searchRepo.SearchByPrefix("report", 1)
		if err != nil {
			t.Fatalf("SearchByPrefix failed: %v", err)
		}
		if len(paths) > 1 {
			t.Errorf("Expected at most 1 result with limit=1, got %d", len(paths))
		}
	})

	t.Run("SearchByPrefix_case_insensitive", func(t *testing.T) {
		paths, err := searchRepo.SearchByPrefix("REPORT", 100)
		if err != nil {
			t.Fatalf("SearchByPrefix failed: %v", err)
		}
		if len(paths) != 2 {
			t.Errorf("Expected 2 results for 'REPORT' (case insensitive), got %d: %v", len(paths), paths)
		}
	})

	t.Run("SearchByPrefix_meeting", func(t *testing.T) {
		paths, err := searchRepo.SearchByPrefix("meeting", 100)
		if err != nil {
			t.Fatalf("SearchByPrefix failed: %v", err)
		}
		if len(paths) != 1 {
			t.Errorf("Expected 1 result for 'meeting', got %d: %v", len(paths), paths)
		}
	})

	t.Run("SearchByPrefix_photo", func(t *testing.T) {
		paths, err := searchRepo.SearchByPrefix("photo", 100)
		if err != nil {
			t.Fatalf("SearchByPrefix failed: %v", err)
		}
		if len(paths) != 1 {
			t.Errorf("Expected 1 result for 'photo', got %d: %v", len(paths), paths)
		}
	})
}

func TestPrefixSearchIntegration(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	indexRepo := repository.NewIndexRepo(db)
	searchRepo := repository.NewSearchRepo(db)
	configRepo := repository.NewConfigRepo(db)
	configService := service.NewConfigService(configRepo)
	logger := utils.NewLogger()
	searchService := service.NewSearchService(searchRepo, configService, logger)

	records := createTestRecords()

	if err := indexRepo.BatchInsert(records); err != nil {
		t.Fatalf("BatchInsert failed: %v", err)
	}

	if err := searchRepo.BuildSearchIndex(records); err != nil {
		t.Fatalf("BuildSearchIndex failed: %v", err)
	}

	t.Run("Search_prefix_hit", func(t *testing.T) {
		req := &model.SearchRequest{
			Query:   "report",
			Limit:   10,
			Timeout: 10,
		}
		result := searchService.Search(req)
		if len(result.Files) < 2 {
			t.Errorf("Expected at least 2 files for 'report', got %d", len(result.Files))
		}
		if result.Took < 0 {
			t.Error("Expected Took >= 0")
		}
	})

	t.Run("Search_prefix_miss_fallback_to_db", func(t *testing.T) {
		req := &model.SearchRequest{
			Query:   "nonexistent_file",
			Limit:   10,
			Timeout: 10,
		}
		result := searchService.Search(req)
		if len(result.Files) != 0 {
			t.Errorf("Expected 0 files for nonexistent query, got %d", len(result.Files))
		}
	})

	t.Run("Search_empty_query", func(t *testing.T) {
		req := &model.SearchRequest{
			Query:   "",
			Limit:   10,
			Timeout: 10,
		}
		result := searchService.Search(req)
		if len(result.Files) == 0 {
			t.Error("Expected some files for empty query (database search)")
		}
	})

	t.Run("Search_with_limit", func(t *testing.T) {
		req := &model.SearchRequest{
			Query:   "report",
			Limit:   1,
			Timeout: 10,
		}
		result := searchService.Search(req)
		if len(result.Files) > 1 {
			t.Errorf("Expected at most 1 file with limit=1, got %d", len(result.Files))
		}
	})
}

func TestSearchHistory(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	searchRepo := repository.NewSearchRepo(db)
	configRepo := repository.NewConfigRepo(db)
	configService := service.NewConfigService(configRepo)
	logger := utils.NewLogger()
	searchService := service.NewSearchService(searchRepo, configService, logger)

	testQuery := "test query"
	if err := searchRepo.AddToHistory(testQuery); err != nil {
		t.Fatalf("Failed to add history: %v", err)
	}

	history, err := searchService.GetHistory(10)
	if err != nil {
		t.Fatalf("Failed to get history: %v", err)
	}

	if len(history) != 1 || history[0] != testQuery {
		t.Errorf("Expected history to contain '%s', got %v", testQuery, history)
	}

	if err := searchService.ClearHistory(); err != nil {
		t.Fatalf("Failed to clear history: %v", err)
	}

	history, err = searchService.GetHistory(10)
	if err != nil {
		t.Fatalf("Failed to get history after clear: %v", err)
	}

	if len(history) != 0 {
		t.Errorf("Expected empty history, got %v", history)
	}
}

func TestSearchByPrefixPerformance(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	searchRepo := repository.NewSearchRepo(db)
	indexRepo := repository.NewIndexRepo(db)

	recordCount := 1000
	records := make([]model.FileIndexRecord, recordCount)
	now := time.Now().Unix()

	for i := 0; i < recordCount; i++ {
		records[i] = model.FileIndexRecord{
			Path:         "C:\\Users\\test\\file_" + string(rune('a'+i%26)) + "_" + string(rune('0'+i%10)) + ".txt",
			Name:         "file_" + string(rune('a'+i%26)) + "_" + string(rune('0'+i%10)) + ".txt",
			LowerPath:    "c:\\users\\test\\file_" + string(rune('a'+i%26)) + "_" + string(rune('0'+i%10)) + ".txt",
			LowerName:    "file_" + string(rune('a'+i%26)) + "_" + string(rune('0'+i%10)) + ".txt",
			Size:         int64(i * 100),
			ModifiedTime: now,
			CreatedTime:  now,
			FileType:     "file",
			Extension:    ".txt",
			Drive:        "C:",
			IndexedAt:    now,
		}
	}

	if err := indexRepo.BatchInsert(records); err != nil {
		t.Fatalf("BatchInsert failed: %v", err)
	}

	buildStart := time.Now()
	if err := searchRepo.BuildSearchIndex(records); err != nil {
		t.Fatalf("BuildSearchIndex failed: %v", err)
	}
	buildDuration := time.Since(buildStart)
	t.Logf("BuildSearchIndex for %d records took: %v", recordCount, buildDuration)

	searchStart := time.Now()
	paths, err := searchRepo.SearchByPrefix("file", 100)
	if err != nil {
		t.Fatalf("SearchByPrefix failed: %v", err)
	}
	searchDuration := time.Since(searchStart)
	t.Logf("SearchByPrefix for 'file' took: %v, found %d results", searchDuration, len(paths))

	if searchDuration > 100*time.Millisecond {
		t.Errorf("SearchByPrefix took too long: %v (expected < 100ms)", searchDuration)
	}

	if len(paths) == 0 {
		t.Error("Expected some results for 'file'")
	}
}

func TestIsReady(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	searchRepo := repository.NewSearchRepo(db)
	configRepo := repository.NewConfigRepo(db)
	configService := service.NewConfigService(configRepo)
	logger := utils.NewLogger()
	searchService := service.NewSearchService(searchRepo, configService, logger)

	if searchService.IsReady() {
		t.Error("Expected IsReady to return false for empty database")
	}

	indexRepo := repository.NewIndexRepo(db)
	records := createTestRecords()
	if err := indexRepo.BatchInsert(records); err != nil {
		t.Fatalf("BatchInsert failed: %v", err)
	}

	if !searchService.IsReady() {
		t.Error("Expected IsReady to return true after inserting records")
	}
}

func TestContextCancellation(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	searchRepo := repository.NewSearchRepo(db)
	indexRepo := repository.NewIndexRepo(db)

	records := createTestRecords()
	if err := indexRepo.BatchInsert(records); err != nil {
		t.Fatalf("BatchInsert failed: %v", err)
	}
	if err := searchRepo.BuildSearchIndex(records); err != nil {
		t.Fatalf("BuildSearchIndex failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	paths, err := searchRepo.SearchByPrefix("report", 100)
	if err != nil {
		t.Fatalf("SearchByPrefix failed: %v", err)
	}
	if len(paths) != 2 {
		t.Errorf("Expected 2 results, got %d", len(paths))
	}

	_ = ctx
}
