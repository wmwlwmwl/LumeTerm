package wailsapp

import (
	"encoding/json"
	"fmt"
	"lumeterm/internal/config"
	"lumeterm/internal/programfonts"
	"net/http"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func (a *App) GetProgramDirectory() string {
	return getProgramDirectory()
}

func (a *App) GetThemePackagesDirectory() (string, error) {
	return a.configManager.GetThemePackagesDirectory()
}

func (a *App) GetThemePackageSettings() map[string]interface{} {
	return config.ThemePackageSettingsToMap(a.configManager.GetThemePackageSettings())
}

func (a *App) SaveThemePackageSettings(payload map[string]string) error {
	return a.configManager.SaveThemePackageSettings(config.ThemePackageSettings{
		ThemeMode:           payload["themeMode"],
		LightThemePackageID: payload["lightThemePackageId"],
		DarkThemePackageID:  payload["darkThemePackageId"],
	})
}

func (a *App) ListThemePackages() ([]map[string]interface{}, error) {
	items, err := a.configManager.ListThemePackages()
	if err != nil {
		return nil, err
	}
	result := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		result = append(result, config.ThemePackageSummaryToMap(item))
	}
	return result, nil
}

func (a *App) SelectThemePackageFiles() ([]string, error) {
	return openMultipleFilesDialog("选择主题包文件", "", []application.FileFilter{
		{DisplayName: "主题包 (*.json)", Pattern: "*.json"},
	})
}

func (a *App) ImportThemePackageFiles(paths []string) ([]map[string]interface{}, error) {
	items, err := a.configManager.ImportThemePackageFiles(paths)
	if err != nil {
		return nil, err
	}
	result := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		result = append(result, config.ThemePackageSummaryToMap(item))
	}
	return result, nil
}

func (a *App) DeleteThemePackage(themeID string) error {
	return a.configManager.DeleteThemePackage(themeID)
}

func (a *App) CopyThemePackageToMode(themeID string, targetMode string) (map[string]interface{}, error) {
	item, err := a.configManager.CopyThemePackageToMode(themeID, targetMode)
	if err != nil {
		return nil, err
	}
	return config.ThemePackageSummaryToMap(item), nil
}

func getGitHubContributorsOnce(client *http.Client) ([]GitHubContributor, error) {
	request, err := http.NewRequest(http.MethodGet, githubContributorsAPIURL, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "LumeTerm")
	request.Header.Set("X-Requested-With", "XMLHttpRequest")
	request.Header.Set("Referer", githubContributorsRefererURL)

	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github contributors request failed: %s", response.Status)
	}

	var contributors []GitHubContributor
	if err := json.NewDecoder(response.Body).Decode(&contributors); err != nil {
		return nil, err
	}
	if contributors == nil {
		return []GitHubContributor{}, nil
	}
	return contributors, nil
}

func (a *App) GetGitHubContributors() ([]GitHubContributor, error) {
	client := &http.Client{Timeout: githubContributorsRequestTimeout}
	var lastErr error
	for attempt := 0; attempt <= githubContributorsMaxRetries; attempt++ {
		contributors, err := getGitHubContributorsOnce(client)
		if err == nil {
			return contributors, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("github contributors request failed")
	}
	return nil, lastErr
}

func (a *App) ListProgramFonts() ([]programfonts.ProgramFontInfo, error) {
	return programfonts.ListFonts(getProgramDirectory())
}

func (a *App) SelectProgramFontFiles() ([]string, error) {
	return openMultipleFilesDialog("选择字体文件", "", []application.FileFilter{
		{DisplayName: "字体文件 (*.ttf;*.otf;*.ttc;*.woff;*.woff2)", Pattern: "*.ttf;*.otf;*.ttc;*.woff;*.woff2"},
	})
}

func (a *App) ImportProgramFontFiles(paths []string) ([]programfonts.ProgramFontInfo, error) {
	fontsDirectory, err := programfonts.EnsureDir(getProgramDirectory())
	if err != nil {
		return nil, err
	}
	imported := make([]programfonts.ProgramFontInfo, 0, len(paths))
	seen := map[string]bool{}
	for _, path := range paths {
		fontInfo, copyErr := programfonts.CopyFile(path, fontsDirectory)
		if copyErr != nil {
			return nil, copyErr
		}
		if seen[fontInfo.FileName] {
			continue
		}
		seen[fontInfo.FileName] = true
		imported = append(imported, fontInfo)
	}
	return imported, nil
}

func (a *App) DeleteProgramFont(fileName string) error {
	return programfonts.DeleteFile(fileName, getProgramDirectory())
}
