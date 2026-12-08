package atomicfile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// 同一路径被并发写入时不能互相踩踏：所有写入都应成功，最终文件是某一次完整的内容，
// 且不残留临时文件。
func TestWriteConcurrent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "concurrent.json")
	const writers = 8
	const rounds = 20

	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			payload := []byte(fmt.Sprintf(`{"writer":%d}`, w))
			for i := 0; i < rounds; i++ {
				if err := Write(path, payload, 0600); err != nil {
					errs <- err
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Write failed: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read final file: %v", err)
	}
	var got struct {
		Writer int `json:"writer"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("final file corrupted: %v (content %q)", err, data)
	}
	if got.Writer < 0 || got.Writer >= writers {
		t.Fatalf("unexpected final content: %q", data)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "concurrent.json" {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("unexpected leftover files: %v", names)
	}
}
