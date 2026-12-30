package wailsapp

import (
	"context"
	"encoding/base64"
	"fmt"
	"lumeterm/internal/config"
	"lumeterm/internal/localopen"
	"lumeterm/internal/programfonts"
	"lumeterm/internal/sshmanager"
	"lumeterm/internal/transfer"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// ListDir lists directory contents via SFTP
func (a *App) ListDir(sessionId string, path string) ([]map[string]interface{}, error) {
	return a.sshManager.ListDir(sessionId, path)
}

// ReadFile reads a file's content via SFTP
func (a *App) ReadFile(sessionId string, path string) (string, error) {
	return a.sshManager.ReadFile(sessionId, path)
}

// WriteFile writes content to a file via SFTP
func (a *App) WriteFile(sessionId string, path string, content string) error {
	return a.sshManager.WriteFile(sessionId, path, content)
}

// appFileOperationSeq 为未传 operationId 的调用生成兜底 id（老前端兼容）。
var appFileOperationSeq atomic.Uint64

// beginFileOperation 为「同步等待型远端长操作」注册可取消 ctx。
// 前端每次操作生成 operationId 并随 binding 传入，取消时调用 AbortFileOperation。
func (a *App) beginFileOperation(sessionId string, operationId string) (context.Context, func(), error) {
	if a == nil || a.sshManager == nil {
		return nil, nil, fmt.Errorf("ssh manager unavailable")
	}
	opID := strings.TrimSpace(operationId)
	if opID == "" {
		opID = fmt.Sprintf("fileop-%d-%d", time.Now().UnixNano(), appFileOperationSeq.Add(1))
	}
	return a.sshManager.BeginFileOperation(sessionId, opID)
}

// AbortFileOperation 取消指定 operationId 的文件操作（压缩/解压/预览/chmod/删除）。
func (a *App) AbortFileOperation(operationId string) error {
	if a == nil || a.sshManager == nil {
		return fmt.Errorf("ssh manager unavailable")
	}
	return a.sshManager.AbortFileOperation(strings.TrimSpace(operationId))
}

// DeleteItem deletes a file or directory via SFTP
func (a *App) DeleteItem(sessionId string, path string, isDir bool, operationId string) error {
	ctx, done, err := a.beginFileOperation(sessionId, operationId)
	if err != nil {
		return err
	}
	defer done()
	return a.sshManager.DeleteItemContext(ctx, sessionId, path, isDir)
}

// DeleteItemShell 用 rm -rf 删除
func (a *App) DeleteItemShell(sessionId string, path string, operationId string) error {
	ctx, done, err := a.beginFileOperation(sessionId, operationId)
	if err != nil {
		return err
	}
	defer done()
	return a.sshManager.DeleteItemShellContext(ctx, sessionId, path)
}

// BatchDeleteItemShell 用一条rm -rf path1 path2 ... 批量删除
func (a *App) BatchDeleteItemShell(sessionId string, paths []string, operationId string) error {
	ctx, done, err := a.beginFileOperation(sessionId, operationId)
	if err != nil {
		return err
	}
	defer done()
	return a.sshManager.BatchDeleteItemShellContext(ctx, sessionId, paths)
}

// Mkdir creates a directory via SFTP
func (a *App) Mkdir(sessionId string, path string) error {
	return a.sshManager.Mkdir(sessionId, path)
}

// RenameItem renames a file or directory via SFTP
func (a *App) RenameItem(sessionId string, oldPath string, newPath string) error {
	return a.sshManager.RenameItem(sessionId, oldPath, newPath)
}

// CopyItem copies a file or directory within the same server (server-local cp -a).
func (a *App) CopyItem(sessionId string, srcPath string, dstPath string) error {
	return a.sshManager.CopyItem(sessionId, srcPath, dstPath)
}

// MoveItem moves a file or directory within the same server (server-local mv).
func (a *App) MoveItem(sessionId string, srcPath string, dstPath string) error {
	return a.sshManager.MoveItem(sessionId, srcPath, dstPath)
}

// GetChmodDialogSettings returns remembered chmod dialog preferences
func (a *App) GetChmodDialogSettings() map[string]interface{} {
	return a.configManager.GetChmodDialogSettings()
}

func (a *App) GetFileManagerSettings() map[string]interface{} {
	return a.configManager.GetFileManagerSettings()
}

func (a *App) SaveTransferTuningSettings(maxPacketKiB int, maxRequestsPerFile int, concurrentWrites bool, applyToSharedClient bool) error {
	if err := a.configManager.SaveTransferTuningSettings(maxPacketKiB, maxRequestsPerFile, concurrentWrites, applyToSharedClient); err != nil {
		return err
	}
	a.sshManager.ApplyTransferTuning(a.configManager.GetTransferTuningSettings())
	return nil
}

// SaveChmodDialogSettings persists chmod dialog preferences
func (a *App) SaveChmodDialogSettings(mode string, includeSubdirectories bool) error {
	return a.configManager.SaveChmodDialogSettings(mode, includeSubdirectories)
}

func (a *App) SetChmodAutoApplyLastSettings(enabled bool) error {
	return a.configManager.SetChmodAutoApplyLastSettings(enabled)
}

func (a *App) SetFileManagerDoubleClickUncompressArchive(enabled bool) error {
	return a.configManager.SetFileManagerDoubleClickUncompressArchive(enabled)
}

func (a *App) SetFileManagerAutoRefreshDisabled(disabled bool) error {
	return a.configManager.SetFileManagerAutoRefreshDisabled(disabled)
}

func (a *App) SetFileManagerSmartUncompressConflictStrategy(strategy string) error {
	return a.configManager.SetFileManagerSmartUncompressConflictStrategy(strategy)
}

func (a *App) ListOwnershipCandidates(sessionId string) (sshmanager.OwnershipCandidates, error) {
	return a.sshManager.ListOwnershipCandidates(sessionId)
}

func (a *App) GetPathOwnership(sessionId string, path string) (sshmanager.PathOwnershipInfo, error) {
	return a.sshManager.GetPathOwnership(sessionId, path)
}

func (a *App) ResolveDirectoryPath(sessionId string, path string) (string, error) {
	return a.sshManager.ResolveDirectoryPath(sessionId, path)
}

func (a *App) ChownFile(sessionId string, path string, owner string, group string, recursive bool, operationId string) error {
	ctx, done, err := a.beginFileOperation(sessionId, operationId)
	if err != nil {
		return err
	}
	defer done()
	return a.sshManager.ChownFileContext(ctx, sessionId, path, owner, group, recursive)
}

// ChmodFile changes file permissions via SFTP or recursively via chmod -R
func (a *App) ChmodFile(sessionId string, path string, mode string, recursive bool, operationId string) error {
	ctx, done, err := a.beginFileOperation(sessionId, operationId)
	if err != nil {
		return err
	}
	defer done()
	return a.sshManager.ChmodFileContext(ctx, sessionId, path, mode, recursive)
}

// CompressItem archives a file or directory on the remote server
func (a *App) CompressItem(sessionId string, remotePath string, operationId string) error {
	ctx, done, err := a.beginFileOperation(sessionId, operationId)
	if err != nil {
		return err
	}
	defer done()
	return a.sshManager.CompressItemContext(ctx, sessionId, remotePath)
}

// PreviewSmartUncompressItem previews smart extract destination without modifying files.
func (a *App) PreviewSmartUncompressItem(sessionId string, remotePath string, operationId string) (map[string]interface{}, error) {
	ctx, done, err := a.beginFileOperation(sessionId, operationId)
	if err != nil {
		return nil, err
	}
	defer done()
	return a.sshManager.PreviewSmartUncompressItemContext(ctx, sessionId, remotePath)
}

// UncompressItemWithStrategy extracts an archive on the remote server using a caller-provided conflict strategy.
func (a *App) UncompressItemWithStrategy(sessionId string, remotePath string, strategy string, operationId string) error {
	ctx, done, err := a.beginFileOperation(sessionId, operationId)
	if err != nil {
		return err
	}
	defer done()
	return a.sshManager.UncompressItemWithStrategyContext(ctx, sessionId, remotePath, strategy)
}

// UncompressItem extracts an archive on the remote server using the saved smart extract strategy.
func (a *App) UncompressItem(sessionId string, remotePath string, operationId string) error {
	strategy := "auto_rename"
	if a != nil && a.configManager != nil {
		settings := a.configManager.GetFileManagerSettings()
		if configuredStrategy, ok := settings["smartUncompressConflictStrategy"].(string); ok {
			strategy = config.NormalizeFileManagerSmartUncompressConflictStrategy(configuredStrategy)
		}
	}
	return a.UncompressItemWithStrategy(sessionId, remotePath, strategy, operationId)
}

func (a *App) InstallUnzip(sessionId string) error {
	return a.sshManager.InstallUnzip(sessionId)
}

// UploadLocalFile uploads a local file to a remote directory (no dialog)
func (a *App) UploadLocalFile(sessionId string, localFile string, remoteDir string) error {
	return a.sshManager.UploadFile(sessionId, localFile, remoteDir)
}

// UploadLocalDir recursively uploads a local directory to a remote directory (no dialog)
func (a *App) UploadLocalDir(sessionId string, localDir string, remoteDir string) error {
	return a.sshManager.UploadDir(sessionId, localDir, remoteDir)
}

// UploadFileContent uploads file content from memory to a remote path
func (a *App) UploadFileContent(sessionId string, fileName string, remoteDir string, content []byte) error {
	return a.sshManager.UploadFileContent(sessionId, fileName, remoteDir, content)
}

// UploadFileContentBase64 通过 base64 编码上传文件内容，避免前端内存爆炸
func (a *App) UploadFileContentBase64(sessionId string, fileName string, remoteDir string, base64Content string) error {
	return a.sshManager.UploadFileContentBase64(sessionId, fileName, remoteDir, base64Content)
}

func (a *App) BeginChunkedUploadTask(sessionId string, remoteDir string, maxClients int) (string, error) {
	return a.sshManager.BeginChunkedUploadTask(sessionId, remoteDir, maxClients)
}

func (a *App) BeginChunkedUploadFile(taskID string, relativePath string, size int64, totalChunks int) (string, error) {
	return a.sshManager.BeginChunkedUploadFile(taskID, relativePath, size, totalChunks)
}

func (a *App) UploadChunkBase64(taskID string, fileID string, chunkIndex int, offset int64, base64Content string) error {
	return a.sshManager.UploadChunkBase64(taskID, fileID, chunkIndex, offset, base64Content)
}

func (a *App) CompleteChunkedUploadFile(taskID string, fileID string) error {
	return a.sshManager.CompleteChunkedUploadFile(taskID, fileID)
}

func (a *App) AbortChunkedUploadFile(taskID string, fileID string) error {
	return a.sshManager.AbortChunkedUploadFile(taskID, fileID)
}

func (a *App) FinishChunkedUploadTask(taskID string) error {
	return a.sshManager.FinishChunkedUploadTask(taskID)
}

func (a *App) AbortChunkedUploadTask(taskID string) error {
	return a.sshManager.AbortChunkedUploadTask(taskID)
}

// UploadFile opens a file dialog to select a local file and uploads it to the remote path
func (a *App) UploadFile(sessionId string, remotePath string) error {
	filepaths, err := openFileDialog("Select File to Upload", "", nil)
	if err != nil || filepaths == "" {
		return err
	}
	return a.sshManager.UploadFile(sessionId, filepaths, remotePath)
}

func (a *App) SelectUploadFiles() ([]string, error) {
	return openMultipleFilesDialog("Select Files to Upload", "", nil)
}

// SelectAIComposerImages 通过系统对话框选择本地图片并返回 data URL。
// 不走 WebView2 内置文件选择器：其关闭时的焦点恢复会让 Wails 直接退出进程。
func (a *App) SelectAIComposerImages() ([]string, error) {
	paths, err := openMultipleFilesDialog("Select Images", "", []application.FileFilter{
		{DisplayName: "Images", Pattern: "*.png;*.jpg;*.jpeg;*.gif;*.webp;*.bmp"},
	})
	if err != nil {
		return nil, err
	}
	images := make([]string, 0, len(paths))
	for _, path := range paths {
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		images = append(images, "data:"+http.DetectContentType(content)+";base64,"+base64.StdEncoding.EncodeToString(content))
	}
	return images, nil
}

func (a *App) SelectUploadDirectory() (string, error) {
	return openDirectoryDialog("Select Folder to Upload", "")
}

func (a *App) SelectDownloadFilePath(remotePath string, defaultDir string) (string, error) {
	filename := filepath.Base(remotePath)
	defaultDirectory := resolveDownloadDefaultDirectory(defaultDir)
	if defaultDirectory != "" {
		_ = os.MkdirAll(defaultDirectory, 0o755)
	}
	return saveFileDialog("Save File", filename, defaultDirectory, nil)
}

func (a *App) SelectDownloadDirectory(defaultDir string) (string, error) {
	defaultDirectory := resolveDownloadDefaultDirectory(defaultDir)
	if defaultDirectory != "" {
		_ = os.MkdirAll(defaultDirectory, 0o755)
	}
	return openDirectoryDialog("Select Download Directory", defaultDirectory)
}

func (a *App) UploadLocalPathsCompressed(sessionId string, uploadID string, maxConcurrent int, localPaths []string, remoteDir string) error {
	return a.sshManager.UploadLocalPathsCompressed(sessionId, uploadID, maxConcurrent, localPaths, remoteDir)
}

func (a *App) AutoRepairCompressedUploadTargets(sessionId string, localPaths []string, remoteDir string) error {
	return a.sshManager.AutoRepairCompressedUploadTargets(sessionId, localPaths, remoteDir)
}

func (a *App) AbortCompressedUpload(sessionId string) error {
	return a.sshManager.AbortCompressedUpload(sessionId)
}

func resolveDownloadDefaultDirectory(template string) string {
	programDir := getProgramDirectory()
	trimmed := strings.TrimSpace(template)
	if trimmed == "" {
		trimmed = "${APP_DIR}\\download"
	}
	resolved := strings.ReplaceAll(trimmed, "${APP_DIR}", programDir)
	resolved = strings.ReplaceAll(resolved, "%APP_DIR%", programDir)
	resolved = strings.ReplaceAll(resolved, "\\", string(os.PathSeparator))
	resolved = strings.ReplaceAll(resolved, "/", string(os.PathSeparator))
	if !filepath.IsAbs(resolved) && programDir != "" {
		resolved = filepath.Join(programDir, resolved)
	}
	absolutePath, err := filepath.Abs(resolved)
	if err == nil {
		resolved = absolutePath
	}
	return filepath.Clean(resolved)
}

func resolveDownloadBasePath(remotePath string, defaultDir string, isDirectory bool) string {
	defaultDirectory := resolveDownloadDefaultDirectory(defaultDir)
	if defaultDirectory == "" {
		return ""
	}
	baseName := filepath.Base(strings.TrimSpace(remotePath))
	if isDirectory {
		baseName = transfer.RemoteDownloadBaseName(remotePath)
	}
	return filepath.Join(defaultDirectory, baseName)
}

func resolveDownloadLocalPath(localPath string, isDirectory bool, optionsJSON string) string {
	cleaned := filepath.Clean(strings.TrimSpace(localPath))
	if cleaned == "" {
		return ""
	}
	options := transfer.ParseDownloadConflictOptions(optionsJSON)
	if options.StrategyFor(".") != transfer.DownloadConflictStrategyAutoRename {
		return cleaned
	}
	if _, err := os.Stat(cleaned); os.IsNotExist(err) {
		return cleaned
	}
	renamedPath, err := transfer.BuildDownloadRenamedPath(cleaned, options.RenameSuffixMode, isDirectory)
	if err != nil {
		return cleaned
	}
	return renamedPath
}

func resolveDownloadTargetPath(remotePath string, defaultDir string, isDirectory bool, optionsJSON string) string {
	basePath := resolveDownloadBasePath(remotePath, defaultDir, isDirectory)
	if basePath == "" {
		return ""
	}
	return resolveDownloadLocalPath(basePath, isDirectory, optionsJSON)
}

func (a *App) GetProgramFontDataURL(fileName string) (string, error) {
	return programfonts.DataURL(fileName, getProgramDirectory())
}

func (a *App) ResolveDownloadPath(remotePath string, defaultDir string, isDirectory bool, optionsJSON string) string {
	return resolveDownloadTargetPath(remotePath, defaultDir, isDirectory, optionsJSON)
}

func (a *App) ResolveDownloadLocalPath(localPath string, isDirectory bool, optionsJSON string) string {
	return resolveDownloadLocalPath(localPath, isDirectory, optionsJSON)
}

func (a *App) PreviewDownloadConflicts(sessionId string, remotePath string, localPath string, isDirectory bool) ([]map[string]interface{}, error) {
	return a.sshManager.PreviewDownloadConflicts(sessionId, remotePath, localPath, isDirectory)
}

func (a *App) DownloadFile(sessionId string, remotePath string, defaultDir string) error {
	localPath := resolveDownloadTargetPath(remotePath, defaultDir, false, "")
	if localPath == "" {
		return fmt.Errorf("failed to resolve download path")
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		return err
	}
	return a.sshManager.DownloadFile(sessionId, remotePath, localPath)
}

func (a *App) DownloadFileToLocal(sessionId string, downloadID string, remotePath string, localPath string, optionsJSON string) error {
	return a.sshManager.DownloadFileToLocal(sessionId, downloadID, remotePath, localPath, optionsJSON)
}

func (a *App) DownloadDirectoryToLocal(sessionId string, downloadID string, remotePath string, localDir string, optionsJSON string) error {
	return a.sshManager.DownloadDirectoryToLocal(sessionId, downloadID, remotePath, localDir, optionsJSON)
}

func (a *App) DownloadDirectoryCompressed(sessionId string, downloadID string, remotePath string, localDir string, optionsJSON string) error {
	return a.sshManager.DownloadDirectoryCompressed(sessionId, downloadID, remotePath, localDir, optionsJSON)
}

func (a *App) AbortDownloadTransfer(identifier string) error {
	return a.sshManager.AbortDownloadTransfer(identifier)
}

func (a *App) OpenLocalPathInExplorer(localPath string, isDirectory bool) error {
	return localopen.Reveal(localPath, isDirectory)
}

// ReadPrivateKeyFile opens a file dialog to read a private key file
func (a *App) ReadPrivateKeyFile() (string, error) {
	keyPath, err := openFileDialog("选择私钥文件", "", nil)
	if err != nil || keyPath == "" {
		return "", err
	}
	content, err := os.ReadFile(keyPath)
	if err != nil {
		return "", err
	}
	return string(content), nil
}
