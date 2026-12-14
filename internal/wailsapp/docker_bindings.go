package wailsapp

import (
	"fmt"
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
