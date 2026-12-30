package config

import (
	"encoding/json"
	"fmt"
	"log"
	"lumeterm/internal/atomicfile"
	"os"
	"path/filepath"
	"strings"

	"github.com/studio-b12/gowebdav"
)

// WEBDAV
type WebdavConfig struct {
	Url        string `json:"url"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	RemotePath string `json:"remotePath"`
	MaxBackups int    `json:"maxBackups"`
}

func (c *ConfigManager) GetWebdavConfig() map[string]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.getWebdavConfigLocked()
}

// getWebdavConfigLocked 读取 WebDAV 配置，调用方需持有 c.mu
func (c *ConfigManager) getWebdavConfigLocked() map[string]string {
	data, err := os.ReadFile(c.davFile)
	if err != nil {
		return nil
	}
	var conf WebdavConfig
	if err := json.Unmarshal(data, &conf); err != nil {
		log.Printf("[getWebdavConfigLocked] json.Unmarshal failed: %v", err)
		return nil
	}
	return map[string]string{
		"url":        conf.Url,
		"username":   c.decrypt(conf.Username),
		"password":   c.decrypt(conf.Password),
		"remotePath": conf.RemotePath,
		"maxBackups": fmt.Sprintf("%d", conf.MaxBackups),
	}
}

func (c *ConfigManager) SaveWebdavConfig(config map[string]string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	pass := config["password"]
	if pass == "" {
		existing := c.getWebdavConfigLocked()
		if existing != nil && existing["password"] != "" {
			pass = existing["password"]
		}
	}

	maxBackups := parseIntOrDefault(config["maxBackups"], 0)

	encUser, err := c.encrypt(config["username"])
	if err != nil {
		return fmt.Errorf("encrypt username: %w", err)
	}
	encPass, err := c.encrypt(pass)
	if err != nil {
		return fmt.Errorf("encrypt password: %w", err)
	}

	conf := WebdavConfig{
		Url:        config["url"],
		Username:   encUser,
		Password:   encPass,
		RemotePath: config["remotePath"],
		MaxBackups: maxBackups,
	}
	if conf.RemotePath == "" {
		conf.RemotePath = "/LumeTerm/"
	}
	data, err := json.MarshalIndent(conf, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal webdav config: %w", err)
	}
	return atomicfile.Write(c.davFile, data, 0600)
}

func (c *ConfigManager) TestWebdavConnection(url, username, password string) error {
	client := gowebdav.NewClient(url, username, password)
	_, err := client.ReadDir("/")
	return err
}

type webdavStorage struct {
	client     *gowebdav.Client
	remotePath string
}

func (s *webdavStorage) ListFiles() ([]RemoteFile, error) {
	files, err := s.client.ReadDir(s.remotePath)
	if err != nil {
		return nil, err
	}
	result := make([]RemoteFile, 0, len(files))
	for _, f := range files {
		result = append(result, RemoteFile{
			Name:    f.Name(),
			ModTime: f.ModTime(),
			IsDir:   f.IsDir(),
			Size:    f.Size(),
		})
	}
	return result, nil
}

// EnsureRemoteDir 重建 WebDAV 同步根目录（目录被删/404 时由前端「重新创建并重试」调用）。
func (s *webdavStorage) EnsureRemoteDir() error {
	path := strings.TrimSpace(s.remotePath)
	if path == "" || path == "/" || path == "." {
		return nil
	}
	if _, err := s.client.ReadDir(path); err == nil {
		return nil
	}
	if err := s.client.MkdirAll(path, 0755); err != nil {
		// 并发创建时可能已存在，再读一次确认
		if _, rerr := s.client.ReadDir(path); rerr == nil {
			return nil
		}
		return fmt.Errorf("创建远程目录 %s 失败: %w", path, err)
	}
	return nil
}

func (s *webdavStorage) ReadFile(name string) ([]byte, error) {
	path := filepath.ToSlash(filepath.Join(s.remotePath, name))
	return s.client.Read(path)
}

func (s *webdavStorage) WriteFile(name string, data []byte) error {
	path := filepath.ToSlash(filepath.Join(s.remotePath, name))
	// ensure dir exists
	if _, err := s.client.ReadDir(s.remotePath); err != nil {
		if mkErr := s.client.MkdirAll(s.remotePath, 0755); mkErr != nil {
			return fmt.Errorf("创建远程目录 %s 失败: %w", s.remotePath, mkErr)
		}
	}
	return s.client.Write(path, data, 0644)
}

func (s *webdavStorage) DeleteFile(name string) error {
	path := filepath.ToSlash(filepath.Join(s.remotePath, name))
	return s.client.Remove(path)
}

func (c *ConfigManager) newWebdavStorage() (RemoteStorage, int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	conf := c.getWebdavConfigLocked()
	if conf == nil {
		return nil, 0, fmt.Errorf("WebDAV not configured")
	}
	client := gowebdav.NewClient(conf["url"], conf["username"], conf["password"])
	maxBackups := parseIntOrDefault(conf["maxBackups"], 0)
	return &webdavStorage{
		client:     client,
		remotePath: conf["remotePath"],
	}, maxBackups, nil
}

// BackupToWebdav 备份到 WebDAV
func (c *ConfigManager) BackupToWebdav() (map[string]interface{}, error) {
	return c.backupTo("webdav", c.newWebdavStorage)
}

// ListWebdavBackups 列出 WebDAV 备份
func (c *ConfigManager) ListWebdavBackups() ([]map[string]interface{}, error) {
	return c.listBackupsFrom(c.newWebdavStorage)
}

// SyncFromWebdav 手动合并同步
func (c *ConfigManager) SyncFromWebdav() (map[string]interface{}, error) {
	return c.syncFrom("webdav", c.newWebdavStorage)
}

func (c *ConfigManager) RestoreFromWebdavFile(filename string) (map[string]interface{}, error) {
	return c.restoreFrom("webdav", c.newWebdavStorage, filename, c.GetRecoveryPassword())
}

// RestoreFromWebdavFileWithPassword 用用户输入的密码恢复（恢复失败时的兜底入口）。
func (c *ConfigManager) RestoreFromWebdavFileWithPassword(filename string, password string) (map[string]interface{}, error) {
	return c.restoreFrom("webdav", c.newWebdavStorage, filename, password)
}
