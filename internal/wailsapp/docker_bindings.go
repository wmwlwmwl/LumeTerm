package wailsapp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (a *App) ListDockerResources(sessionID string, kind string) (map[string]interface{}, error) {
	if a == nil || a.sshManager == nil {
		return nil, fmt.Errorf("ssh manager unavailable")
	}
	return a.sshManager.ListDockerResources(sessionID, kind)
}

func (a *App) InspectDockerResource(sessionID string, kind string, ref string) (map[string]interface{}, error) {
	if a == nil || a.sshManager == nil {
		return nil, fmt.Errorf("ssh manager unavailable")
	}
	return a.sshManager.InspectDockerResource(sessionID, kind, ref)
}

func (a *App) DockerOperation(sessionID string, action string, params map[string]interface{}) (map[string]interface{}, error) {
	if a == nil || a.sshManager == nil {
		return nil, fmt.Errorf("ssh manager unavailable")
	}
	return a.sshManager.DockerOperation(sessionID, action, params)
}

func (a *App) ReadDockerCompose(sessionID string, filePath string) (map[string]interface{}, error) {
	if a == nil || a.sshManager == nil {
		return nil, fmt.Errorf("ssh manager unavailable")
	}
	return a.sshManager.ReadDockerCompose(sessionID, filePath)
}

type dockerHubRepository struct {
	RepoName         string `json:"repo_name"`
	ShortDescription string `json:"short_description"`
	StarCount        int64  `json:"star_count"`
	PullCount        int64  `json:"pull_count"`
	IsOfficial       bool   `json:"is_official"`
}

type dockerHubSearchResponse struct {
	Count   int                   `json:"count"`
	Results []dockerHubRepository `json:"results"`
}

type dockerHubLibraryRepository struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Description string `json:"description"`
	StarCount   int64  `json:"star_count"`
	PullCount   int64  `json:"pull_count"`
}

type dockerHubLibraryResponse struct {
	Count   int                          `json:"count"`
	Results []dockerHubLibraryRepository `json:"results"`
}

// dockerHubGet 请求 Docker Hub 并解析 JSON；返回空字符串表示成功，否则为错误信息。
func dockerHubGet(endpoint string, target interface{}) string {
	client := &http.Client{Timeout: 20 * time.Second}
	response, err := client.Get(endpoint)
	if err != nil {
		return err.Error()
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Sprintf("Docker Hub 返回状态 %d", response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(target); err != nil {
		return err.Error()
	}
	return ""
}

// SearchDockerHub 查询 Docker Hub 镜像仓库（联网操作，不依赖 SSH 会话）。
func (a *App) SearchDockerHub(query string, page int) (map[string]interface{}, error) {
	if page < 1 {
		page = 1
	}
	const pageSize = 20
	endpoint := fmt.Sprintf(
		"https://hub.docker.com/v2/search/repositories/?query=%s&page_size=%d&page=%d",
		url.QueryEscape(strings.TrimSpace(query)), pageSize, page,
	)
	var parsed dockerHubSearchResponse
	if message := dockerHubGet(endpoint, &parsed); message != "" {
		return map[string]interface{}{"success": false, "message": message}, nil
	}
	items := make([]interface{}, 0, len(parsed.Results))
	for _, repo := range parsed.Results {
		items = append(items, map[string]interface{}{
			"name":        strings.TrimPrefix(repo.RepoName, "library/"),
			"fullName":    repo.RepoName,
			"description": repo.ShortDescription,
			"stars":       repo.StarCount,
			"pulls":       repo.PullCount,
			"official":    repo.IsOfficial,
		})
	}
	return map[string]interface{}{
		"success":  true,
		"count":    parsed.Count,
		"page":     page,
		"pageSize": pageSize,
		"items":    items,
	}, nil
}

// ListPopularDockerHub 列出 Docker Hub 官方镜像库（搜索框为空时的默认列表）。
func (a *App) ListPopularDockerHub(page int) (map[string]interface{}, error) {
	if page < 1 {
		page = 1
	}
	const pageSize = 20
	endpoint := fmt.Sprintf("https://hub.docker.com/v2/repositories/library/?page_size=%d&page=%d", pageSize, page)
	var parsed dockerHubLibraryResponse
	if message := dockerHubGet(endpoint, &parsed); message != "" {
		return map[string]interface{}{"success": false, "message": message}, nil
	}
	items := make([]interface{}, 0, len(parsed.Results))
	for _, repo := range parsed.Results {
		namespace := repo.Namespace
		if namespace == "" {
			namespace = "library"
		}
		items = append(items, map[string]interface{}{
			"name":        repo.Name,
			"fullName":    namespace + "/" + repo.Name,
			"description": repo.Description,
			"stars":       repo.StarCount,
			"pulls":       repo.PullCount,
			"official":    namespace == "library",
		})
	}
	return map[string]interface{}{
		"success":  true,
		"count":    parsed.Count,
		"page":     page,
		"pageSize": pageSize,
		"items":    items,
	}, nil
}
