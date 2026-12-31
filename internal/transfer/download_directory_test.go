package transfer

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"lumeterm/internal/localsftp"
)

// 目录下载回归测试：单次遍历 + 并发下载后，内容、空目录、时间戳与进度事件都应与旧行为一致。

type downloadTestBackend struct {
	sshClient *ssh.Client
	client    *sftp.Client
}

func (b downloadTestBackend) ClientEntry(string) (*ssh.Client, *sftp.Client, error) {
	return b.sshClient, b.client, nil
}

func (b downloadTestBackend) SFTPClient(string) (*sftp.Client, error) { return b.client, nil }

func (b downloadTestBackend) ExecuteCommand(context.Context, *ssh.Client, string) (string, error) {
	return "", os.ErrInvalid
}

func (b downloadTestBackend) ExecuteLongCommand(context.Context, *ssh.Client, string) (string, error) {
	return "", os.ErrInvalid
}

func (b downloadTestBackend) DeleteRemote(context.Context, string, string, bool) error { return nil }
func (b downloadTestBackend) MkdirRemote(context.Context, string, string) error        { return nil }
func (b downloadTestBackend) RenameRemote(context.Context, string, string, string) error {
	return nil
}
func (b downloadTestBackend) TryReserveUploadChannel(string) bool { return true }
func (b downloadTestBackend) ReleaseUploadChannels(string, int)   {}

type downloadCaptureSink struct {
	mu     sync.Mutex
	events []DownloadProgress
}

func (s *downloadCaptureSink) Emit(_ string, payload any) {
	if progress, ok := payload.(DownloadProgress); ok {
		s.mu.Lock()
		s.events = append(s.events, progress)
		s.mu.Unlock()
	}
}

func (s *downloadCaptureSink) snapshot() []DownloadProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]DownloadProgress(nil), s.events...)
}

type localTestFS struct {
	root string
}

func (fs localTestFS) resolve(requestPath string) string {
	cleaned := pathpkg.Clean("/" + requestPath)
	return filepath.Join(fs.root, filepath.FromSlash(strings.TrimPrefix(cleaned, "/")))
}

func (fs localTestFS) Fileread(request *sftp.Request) (io.ReaderAt, error) {
	return os.Open(fs.resolve(request.Filepath))
}

func (fs localTestFS) Filewrite(*sftp.Request) (io.WriterAt, error) { return nil, os.ErrInvalid }

func (fs localTestFS) Filecmd(*sftp.Request) error { return os.ErrInvalid }

func (fs localTestFS) Filelist(request *sftp.Request) (sftp.ListerAt, error) {
	switch request.Method {
	case "List":
		entries, err := os.ReadDir(fs.resolve(request.Filepath))
		if err != nil {
			return nil, err
		}
		infos := make([]os.FileInfo, 0, len(entries))
		for _, entry := range entries {
			info, err := entry.Info()
			if err == nil {
				infos = append(infos, info)
			}
		}
		return localTestListerAt(infos), nil
	case "Stat":
		info, err := os.Stat(fs.resolve(request.Filepath))
		if err != nil {
			return nil, err
		}
		return localTestListerAt{info}, nil
	case "Lstat":
		info, err := os.Lstat(fs.resolve(request.Filepath))
		if err != nil {
			return nil, err
		}
		return localTestListerAt{info}, nil
	default:
		return nil, os.ErrInvalid
	}
}

type localTestListerAt []os.FileInfo

func (l localTestListerAt) ListAt(items []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(items, l[offset:])
	if n < len(items) {
		return n, io.EOF
	}
	return n, nil
}

func newLocalTestSFTPClient(t *testing.T, root string) *sftp.Client {
	t.Helper()
	serverConn, clientConn := net.Pipe()
	fs := localTestFS{root: root}
	server := sftp.NewRequestServer(serverConn, sftp.Handlers{
		FileGet:  fs,
		FilePut:  fs,
		FileCmd:  fs,
		FileList: fs,
	})
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve() }()
	client, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatalf("sftp.NewClientPipe: %v", err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
		_ = clientConn.Close()
		_ = serverConn.Close()
		select {
		case <-serveDone:
		case <-time.After(5 * time.Second):
		}
	})
	return client
}

// newLocalSSHSFTP 启动真实 SSH + SFTP 服务（localsftp），让下载走专用 SFTP 通道与并发路径。
func newLocalSSHSFTP(t *testing.T, root string) (*ssh.Client, *sftp.Client) {
	t.Helper()
	server, sshClient, sftpClient, err := localsftp.Start(
		func(requestPath string) string {
			cleaned := pathpkg.Clean("/" + requestPath)
			return filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(cleaned, "/")))
		},
		nil,
	)
	if err != nil {
		t.Fatalf("localsftp.Start: %v", err)
	}
	t.Cleanup(func() {
		_ = sftpClient.Close()
		_ = sshClient.Close()
		_ = server.Close()
	})
	return sshClient, sftpClient
}

func writeTestFile(t *testing.T, path string, content []byte, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
}

func TestDownloadDirectoryToLocalConcurrent(t *testing.T) {
	remoteBase := t.TempDir()
	remoteRoot := filepath.Join(remoteBase, "tree")
	modTime := time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC)
	bigContent := bytes.Repeat([]byte("0123456789abcdef"), 40*1024)
	files := map[string][]byte{
		"a.txt":          []byte("alpha"),
		"sub/b.txt":      bigContent,
		"sub/deep/c.bin": {0x00, 0x01, 0x02, 0xFF},
		"sub/deep/d.txt": []byte("delta"),
	}
	for rel, content := range files {
		writeTestFile(t, filepath.Join(remoteRoot, filepath.FromSlash(rel)), content, modTime)
	}
	if err := os.MkdirAll(filepath.Join(remoteRoot, "empty"), 0o755); err != nil {
		t.Fatalf("mkdir empty: %v", err)
	}
	for _, dir := range []string{"empty", "sub", "sub/deep"} {
		if err := os.Chtimes(filepath.Join(remoteRoot, filepath.FromSlash(dir)), modTime, modTime); err != nil {
			t.Fatalf("chtimes %s: %v", dir, err)
		}
	}

	sshClient, sftpClient := newLocalSSHSFTP(t, remoteBase)
	sink := &downloadCaptureSink{}
	service := NewService(downloadTestBackend{sshClient: sshClient, client: sftpClient}, sink)
	localTarget := filepath.Join(t.TempDir(), "tree")
	if err := service.DownloadDirectoryToLocal("s1", "dl-1", "/tree", localTarget, `{"maxConcurrentFiles":4}`); err != nil {
		t.Fatalf("DownloadDirectoryToLocal: %v", err)
	}

	var wantTotal int64
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(localTarget, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read downloaded %s: %v", rel, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("content mismatch for %s: got %d bytes, want %d", rel, len(got), len(want))
		}
		wantTotal += int64(len(want))
		info, err := os.Stat(filepath.Join(localTarget, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("stat downloaded %s: %v", rel, err)
		}
		if diff := info.ModTime().Sub(modTime); diff < -2*time.Second || diff > 2*time.Second {
			t.Fatalf("mtime mismatch for %s: got %v, want %v", rel, info.ModTime(), modTime)
		}
	}
	for _, dir := range []string{"empty", "sub", "sub/deep"} {
		info, err := os.Stat(filepath.Join(localTarget, filepath.FromSlash(dir)))
		if err != nil || !info.IsDir() {
			t.Fatalf("expected directory %s: info=%v err=%v", dir, info, err)
		}
		if diff := info.ModTime().Sub(modTime); diff < -2*time.Second || diff > 2*time.Second {
			t.Fatalf("dir mtime mismatch for %s: got %v, want %v", dir, info.ModTime(), modTime)
		}
	}

	events := sink.snapshot()
	if len(events) == 0 {
		t.Fatal("expected progress events")
	}
	last := events[len(events)-1]
	if last.Phase != "completed" || last.Status != "completed" {
		t.Fatalf("last progress = %+v, want completed", last)
	}
	if last.BytesTotal != wantTotal || last.BytesDone != wantTotal {
		t.Fatalf("progress bytes = %d/%d, want %d", last.BytesDone, last.BytesTotal, wantTotal)
	}
	// 并发下载的进度事件必须单调不减
	for i := 1; i < len(events); i++ {
		if events[i].BytesDone < events[i-1].BytesDone {
			t.Fatalf("progress regressed: event %d bytesDone=%d < previous %d", i, events[i].BytesDone, events[i-1].BytesDone)
		}
	}
}

func TestDownloadDirectoryToLocalMissingRemoteRoot(t *testing.T) {
	remoteBase := t.TempDir()
	client := newLocalTestSFTPClient(t, remoteBase)
	service := NewService(downloadTestBackend{client: client}, nil)
	localTarget := filepath.Join(t.TempDir(), "missing")
	if err := service.DownloadDirectoryToLocal("s1", "dl-2", "/does-not-exist", localTarget, "{}"); err == nil {
		t.Fatal("expected error for missing remote root")
	}
	if _, err := os.Stat(localTarget); !os.IsNotExist(err) {
		t.Fatalf("target should not exist after failed download, stat err = %v", err)
	}
}

func TestParseDownloadConflictOptionsConcurrency(t *testing.T) {
	cases := []struct {
		name string
		json string
		want int
	}{
		{name: "default", json: "", want: defaultDownloadMaxConcurrentFiles},
		{name: "empty object", json: "{}", want: defaultDownloadMaxConcurrentFiles},
		{name: "configured", json: `{"maxConcurrentFiles":6}`, want: 6},
		{name: "zero falls back", json: `{"maxConcurrentFiles":0}`, want: defaultDownloadMaxConcurrentFiles},
		{name: "negative falls back", json: `{"maxConcurrentFiles":-2}`, want: defaultDownloadMaxConcurrentFiles},
		{name: "clamped to max", json: `{"maxConcurrentFiles":999}`, want: maxDownloadMaxConcurrentFiles},
		{name: "one allowed", json: `{"maxConcurrentFiles":1}`, want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseDownloadConflictOptions(tc.json)
			if got.MaxConcurrentFiles != tc.want {
				t.Fatalf("MaxConcurrentFiles = %d, want %d", got.MaxConcurrentFiles, tc.want)
			}
		})
	}
}

func TestPreviewDownloadConflictsWithTreeWalk(t *testing.T) {
	remoteBase := t.TempDir()
	remoteRoot := filepath.Join(remoteBase, "tree")
	writeTestFile(t, filepath.Join(remoteRoot, "a.txt"), []byte("remote-a"), time.Unix(0, 0))
	writeTestFile(t, filepath.Join(remoteRoot, "sub", "b.txt"), []byte("remote-b"), time.Unix(0, 0))
	localRoot := filepath.Join(t.TempDir(), "tree")
	writeTestFile(t, filepath.Join(localRoot, "a.txt"), []byte("local-a"), time.Unix(0, 0))
	writeTestFile(t, filepath.Join(localRoot, "sub", "b.txt"), []byte("local-b"), time.Unix(0, 0))
	writeTestFile(t, filepath.Join(localRoot, "only-local.txt"), []byte("x"), time.Unix(0, 0))

	client := newLocalTestSFTPClient(t, remoteBase)
	conflicts, err := PreviewDownloadConflicts(client, "/tree", localRoot, true)
	if err != nil {
		t.Fatalf("PreviewDownloadConflicts: %v", err)
	}
	var keys []string
	for _, conflict := range conflicts {
		keys = append(keys, conflict["key"].(string))
	}
	want := []string{".", "a.txt", "sub", "sub/b.txt"}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Fatalf("conflict keys = %v, want %v", keys, want)
	}
}

type fakeTreeDirInfo struct {
	name string
}

func (f fakeTreeDirInfo) Name() string       { return f.name }
func (f fakeTreeDirInfo) Size() int64        { return 0 }
func (f fakeTreeDirInfo) Mode() os.FileMode  { return os.ModeDir | 0o755 }
func (f fakeTreeDirInfo) ModTime() time.Time { return time.Unix(0, 0).UTC() }
func (f fakeTreeDirInfo) IsDir() bool        { return true }
func (f fakeTreeDirInfo) Sys() any           { return nil }

type blockingDirFS struct {
	hangEntered chan struct{}
	hangRelease chan struct{}
	enteredOnce sync.Once
}

func (fs *blockingDirFS) Fileread(*sftp.Request) (io.ReaderAt, error)  { return nil, os.ErrInvalid }
func (fs *blockingDirFS) Filewrite(*sftp.Request) (io.WriterAt, error) { return nil, os.ErrInvalid }
func (fs *blockingDirFS) Filecmd(*sftp.Request) error                  { return nil }
func (fs *blockingDirFS) Filelist(request *sftp.Request) (sftp.ListerAt, error) {
	switch request.Method {
	case "List":
		switch request.Filepath {
		case "/":
			return localTestListerAt{fakeTreeDirInfo{name: "slow"}}, nil
		case "/slow":
			fs.enteredOnce.Do(func() { close(fs.hangEntered) })
			<-fs.hangRelease
			return localTestListerAt{}, nil
		}
		return nil, os.ErrNotExist
	case "Stat", "Lstat":
		switch request.Filepath {
		case "/":
			return localTestListerAt{fakeTreeDirInfo{name: "/"}}, nil
		case "/slow":
			return localTestListerAt{fakeTreeDirInfo{name: "slow"}}, nil
		}
		return nil, os.ErrNotExist
	}
	return nil, os.ErrInvalid
}

// 取消时仍在等待响应的目录读取必须随 walkCtx 一起退出，不能遗留阻塞的读取任务。
func TestCollectRemoteTreeCancelStopsPendingReadDir(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	fs := &blockingDirFS{hangEntered: make(chan struct{}), hangRelease: make(chan struct{})}
	server := sftp.NewRequestServer(serverConn, sftp.Handlers{
		FileGet:  fs,
		FilePut:  fs,
		FileCmd:  fs,
		FileList: fs,
	})
	go func() { _ = server.Serve() }()
	client, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatalf("sftp.NewClientPipe: %v", err)
	}
	t.Cleanup(func() {
		close(fs.hangRelease)
		_ = client.Close()
		_ = server.Close()
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	var touches atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, walkErr := collectRemoteTree(ctx, client, "/", func() { touches.Add(1) })
		done <- walkErr
	}()
	select {
	case <-fs.hangEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("slow directory ReadDir never started")
	}
	cancel()
	select {
	case walkErr := <-done:
		if walkErr == nil {
			t.Fatal("expected error after context cancel")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("collectRemoteTree did not return after context cancel")
	}
	deadline := time.Now().Add(time.Second)
	for touches.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := touches.Load(); got < 3 {
		t.Fatalf("pending ReadDir worker did not exit after cancel: touches=%d", got)
	}
}

func TestCollectRemoteTreeConcurrentReads(t *testing.T) {
	remoteBase := t.TempDir()
	root := filepath.Join(remoteBase, "tree")
	for i := 0; i < 6; i++ {
		writeTestFile(t, filepath.Join(root, "dir", string(rune('a'+i)), "file.txt"), []byte("x"), time.Unix(0, 0))
	}
	client := newLocalTestSFTPClient(t, remoteBase)
	entries, err := collectRemoteTree(context.Background(), client, "/tree", nil)
	if err != nil {
		t.Fatalf("collectRemoteTree: %v", err)
	}
	var relative []string
	for _, entry := range entries {
		relative = append(relative, entry.relativePath)
	}
	// 父目录必须排在子项之前，且结果确定有序
	joined := strings.Join(relative, ",")
	if !strings.HasPrefix(joined, ",") {
		t.Fatalf("root entry should be first, got %q", joined)
	}
	indexOf := func(value string) int {
		for i, item := range relative {
			if item == value {
				return i
			}
		}
		return -1
	}
	if indexOf("dir") < 0 || indexOf("dir/a") < 0 || indexOf("dir/a/file.txt") < 0 {
		t.Fatalf("missing expected entries: %v", relative)
	}
	if indexOf("dir") > indexOf("dir/a") || indexOf("dir/a") > indexOf("dir/a/file.txt") {
		t.Fatalf("parent must precede children: %v", relative)
	}
}

type maliciousNameFS struct {
	name string
}

func (fs *maliciousNameFS) Fileread(*sftp.Request) (io.ReaderAt, error)  { return nil, os.ErrInvalid }
func (fs *maliciousNameFS) Filewrite(*sftp.Request) (io.WriterAt, error) { return nil, os.ErrInvalid }
func (fs *maliciousNameFS) Filecmd(*sftp.Request) error                  { return os.ErrInvalid }
func (fs *maliciousNameFS) Filelist(request *sftp.Request) (sftp.ListerAt, error) {
	switch request.Method {
	case "List":
		if request.Filepath != "/" {
			return localTestListerAt{}, nil
		}
		return localTestListerAt{fakeTreeDirInfo{name: fs.name}}, nil
	case "Stat", "Lstat":
		return localTestListerAt{fakeTreeDirInfo{name: "/"}}, nil
	}
	return nil, os.ErrInvalid
}

func TestValidateRemoteEntryName(t *testing.T) {
	for _, name := range []string{"", ".", "..", "a/b", "/"} {
		if err := validateRemoteEntryName(name); err == nil {
			t.Fatalf("expected %q to be rejected", name)
		}
	}
	if err := validateRemoteEntryName("report-2026.txt"); err != nil {
		t.Fatalf("valid name rejected: %v", err)
	}
	backslashErr := validateRemoteEntryName(`report\2026.txt`)
	if (backslashErr != nil) != (os.PathSeparator == '\\') {
		t.Fatalf("backslash handling mismatch on %s: err=%v", string(os.PathSeparator), backslashErr)
	}
}

// 恶意 SFTP 服务返回 "x/.." 时 pkg/sftp 的 child.Name() 会变成 ".."，收集阶段必须拒绝。
// 含反斜杠的名称只在 Windows 被拒绝，Unix 上是合法文件名。
func TestCollectRemoteTreeRejectsTraversalEntryName(t *testing.T) {
	cases := []struct {
		rawName string
		wantErr bool
	}{
		{"x/..", true},
		{`..\evil`, os.PathSeparator == '\\'},
		{`report\2026.txt`, os.PathSeparator == '\\'},
	}
	for _, tc := range cases {
		t.Run(tc.rawName, func(t *testing.T) {
			serverConn, clientConn := net.Pipe()
			fs := &maliciousNameFS{name: tc.rawName}
			server := sftp.NewRequestServer(serverConn, sftp.Handlers{
				FileGet:  fs,
				FilePut:  fs,
				FileCmd:  fs,
				FileList: fs,
			})
			go func() { _ = server.Serve() }()
			client, err := sftp.NewClientPipe(clientConn, clientConn)
			if err != nil {
				t.Fatalf("sftp.NewClientPipe: %v", err)
			}
			t.Cleanup(func() {
				_ = client.Close()
				_ = server.Close()
				_ = clientConn.Close()
				_ = serverConn.Close()
			})
			entries, err := collectRemoteTree(context.Background(), client, "/", nil)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected entry %q to be rejected, got entries=%v", tc.rawName, entries)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected entry %q to be accepted: %v", tc.rawName, err)
			}
		})
	}
}

func TestResolveLocalDownloadPathRejectsEscape(t *testing.T) {
	tempRoot := filepath.Join(t.TempDir(), "tree")
	for _, relativePath := range []string{filepath.Join("..", "evil"), filepath.Join("sub", "..", "..", "evil")} {
		if _, err := resolveLocalDownloadPath(tempRoot, relativePath); err == nil {
			t.Fatalf("expected %q to be rejected", relativePath)
		}
	}
	if got, err := resolveLocalDownloadPath(tempRoot, ""); err != nil || got != tempRoot {
		t.Fatalf("empty path = %q err=%v, want %q", got, err, tempRoot)
	}
	got, err := resolveLocalDownloadPath(tempRoot, "sub/ok.txt")
	if err != nil {
		t.Fatalf("valid path rejected: %v", err)
	}
	if want := filepath.Join(tempRoot, "sub", "ok.txt"); got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
}

type abortOnDownloadingSink struct {
	service    *Service
	downloadID string
	mu         sync.Mutex
	events     []DownloadProgress
	aborted    bool
}

func (s *abortOnDownloadingSink) Emit(_ string, payload any) {
	progress, ok := payload.(DownloadProgress)
	if !ok {
		return
	}
	s.mu.Lock()
	s.events = append(s.events, progress)
	shouldAbort := !s.aborted && progress.Phase == "downloading"
	if shouldAbort {
		s.aborted = true
	}
	s.mu.Unlock()
	if shouldAbort {
		_ = s.service.AbortDownloadTransfer(s.downloadID)
	}
}

func (s *abortOnDownloadingSink) snapshot() []DownloadProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]DownloadProgress(nil), s.events...)
}

// 取消后只含目录的下载不能重建临时目录、移动目标目录或发送 completed。
func TestDownloadDirectoryToLocalCancelStopsDirectoryOnlyDownload(t *testing.T) {
	remoteBase := t.TempDir()
	if err := os.MkdirAll(filepath.Join(remoteBase, "tree"), 0o755); err != nil {
		t.Fatalf("mkdir tree: %v", err)
	}
	isolatedTemp := t.TempDir()
	t.Setenv("TMPDIR", isolatedTemp)
	t.Setenv("TMP", isolatedTemp)
	t.Setenv("TEMP", isolatedTemp)

	client := newLocalTestSFTPClient(t, remoteBase)
	sink := &abortOnDownloadingSink{downloadID: "dl-cancel"}
	service := NewService(downloadTestBackend{client: client}, sink)
	sink.service = service
	localTarget := filepath.Join(t.TempDir(), "tree")
	err := service.DownloadDirectoryToLocal("s1", "dl-cancel", "/tree", localTarget, "{}")
	if err == nil {
		t.Fatal("expected cancellation error for directory-only download")
	}
	if _, statErr := os.Stat(localTarget); !os.IsNotExist(statErr) {
		t.Fatalf("cancelled download must not create target, stat err = %v", statErr)
	}
	for _, event := range sink.snapshot() {
		if event.Phase == "completed" || event.Status == "completed" {
			t.Fatalf("cancelled download must not emit completed event: %+v", event)
		}
	}
	leftovers, readErr := os.ReadDir(isolatedTemp)
	if readErr != nil {
		t.Fatalf("read isolated temp dir: %v", readErr)
	}
	if len(leftovers) != 0 {
		t.Fatalf("cancelled download leaked temp dir: %v", leftovers)
	}
}
