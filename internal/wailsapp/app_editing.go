package wailsapp

import (
	"fmt"
	goruntime "runtime"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// OpenRemoteFileInSystemEditor downloads a remote file to a local temp path and opens it
// with the OS default application. When readOnly is false, local changes are watched and
// synced back via SFTP; when true (e.g. media files opened for viewing), no watch/sync is set up.
// content may be empty to re-read from remote; non-empty content is used as the initial temp file.
// 编辑大小上限由用户配置（GetFileManagerMaxEditSizeBytes），每次打开实时读取以反映最新设置。
func (a *App) OpenRemoteFileInSystemEditor(sessionId string, remotePath string, content string, readOnly bool) (map[string]interface{}, error) {
	if a.externalEdit == nil {
		return nil, fmt.Errorf("external editor not ready")
	}
	maxBytes := a.configManager.GetFileManagerMaxEditSizeBytes()
	return a.externalEdit.Open(sessionId, remotePath, content, "", readOnly, maxBytes)
}

// OpenRemoteFileWithEditor is like OpenRemoteFileInSystemEditor but launches a specific editor binary/.app.
func (a *App) OpenRemoteFileWithEditor(sessionId string, remotePath string, content string, editorPath string, readOnly bool) (map[string]interface{}, error) {
	if a.externalEdit == nil {
		return nil, fmt.Errorf("external editor not ready")
	}
	maxBytes := a.configManager.GetFileManagerMaxEditSizeBytes()
	return a.externalEdit.Open(sessionId, remotePath, content, editorPath, readOnly, maxBytes)
}

// SetFileManagerMaxEditSize sets the max editable file size (MB), normalized to [1, 50].
func (a *App) SetFileManagerMaxEditSize(mb int) error {
	return a.configManager.SetFileManagerMaxEditSize(mb)
}

// SelectExternalEditor opens a native file dialog for choosing an editor executable.
func (a *App) SelectExternalEditor() (string, error) {
	filters := []application.FileFilter{
		{DisplayName: "Applications", Pattern: "*.*"},
	}
	if goruntime.GOOS == "windows" {
		filters = []application.FileFilter{
			{DisplayName: "Executables (*.exe)", Pattern: "*.exe"},
			{DisplayName: "All files", Pattern: "*.*"},
		}
	}
	path, err := openFileDialog("选择外部编辑器", "", filters)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(path), nil
}

// StopExternalEdit stops watching and cleans temp files for one remote path.
func (a *App) StopExternalEdit(sessionId string, remotePath string) error {
	if a.externalEdit == nil {
		return nil
	}
	return a.externalEdit.Stop(sessionId, remotePath)
}

// ListExternalEditSessions returns active external-edit sessions.
func (a *App) ListExternalEditSessions() []map[string]interface{} {
	if a.externalEdit == nil {
		return nil
	}
	return a.externalEdit.List()
}
