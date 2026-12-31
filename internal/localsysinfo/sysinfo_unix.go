//go:build !windows
// +build !windows

package localsysinfo

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func SystemInfo(session Session, includeNetwork bool, dependencies Dependencies) (map[string]interface{}, error) {
	return systemInfo(session, includeNetwork, false, dependencies)
}

func SystemInfoLite(session Session, dependencies Dependencies) (map[string]interface{}, error) {
	return systemInfo(session, false, true, dependencies)
}

func systemInfo(session Session, includeNetwork bool, lite bool, dependencies Dependencies) (map[string]interface{}, error) {
	_ = session
	scriptPath, cleanup, err := deployProbeScript(dependencies.ProbeScript)
	if err != nil {
		return nil, fmt.Errorf("deploy probe script: %w", err)
	}
	defer cleanup()
	args := []string{scriptPath}
	if includeNetwork {
		args = append(args, "network")
	} else if lite {
		args = append(args, "lite")
	}
	output, err := exec.Command("sh", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("local probe exec: %w", err)
	}
	return dependencies.ParseProbe(string(output), includeNetwork)
}

func FullProcessList(session Session, dependencies Dependencies) ([]map[string]interface{}, error) {
	_ = session
	var command *exec.Cmd
	if runtime.GOOS == "darwin" {
		command = exec.Command("ps", "-eo", "pid,pcpu,rss,user,comm,state,etime,lstart,command", "-r")
		// LC_ALL=C 固定 lstart 格式与小数点，避免 de_DE 等区域输出 "1,5"
		command.Env = append(os.Environ(), "LC_ALL=C")
	} else {
		command = exec.Command("sh", "-c", "LC_ALL=C ps -eo pid,pcpu,rss,user,comm,stat,nlwp,etime,lstart,args --sort=-pcpu 2>/dev/null")
	}
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("ps exec: %w", err)
	}
	if runtime.GOOS == "darwin" {
		return parseMacProcessListOutput(string(output))
	}
	return dependencies.ParseProcessList(string(output))
}

func StaticInfo(session Session, dependencies Dependencies) (map[string]interface{}, error) {
	_ = session
	script := `echo ---OS---
grep PRETTY_NAME /etc/os-release 2>/dev/null || cat /etc/redhat-release 2>/dev/null || cat /etc/issue 2>/dev/null | head -1 || uname -s -r
echo ---TZ---
timedatectl show -p Timezone --value 2>/dev/null || readlink -f /etc/localtime 2>/dev/null | sed 's|.*/zoneinfo/||' || cat /etc/timezone 2>/dev/null || date +'%z'
echo ---CPUINFO---
sysctl -n machdep.cpu.brand_string 2>/dev/null || grep 'model name' /proc/cpuinfo | head -1
echo ---IP---
ip route get 1.1.1.1 2>/dev/null | grep -oE 'src [0-9.]+' | awk '{print $2}' || route -n get 1.1.1.1 2>/dev/null | grep interface | awk '{print $2}' | xargs ipconfig getifaddr 2>/dev/null || hostname -I 2>/dev/null | awk '{print $1}'`
	output, err := exec.Command("sh", "-c", script).Output()
	if err != nil {
		return nil, fmt.Errorf("local static info exec: %w", err)
	}
	return dependencies.ParseStaticInfo(string(output))
}

func KillProcess(session Session, pid string) error {
	_ = session
	return exec.Command("kill", "-9", pid).Run()
}

func ProcessEnvironment(session Session, pid string) ([]string, error) {
	_ = session
	output, err := exec.Command("sh", "-c", "dd if=/proc/"+pid+"/environ bs=262144 count=1 2>/dev/null | tr '\\0' '\\n'").Output()
	if err != nil {
		return nil, err
	}
	return nonEmptyLines(string(output)), nil
}

func nonEmptyLines(output string) []string {
	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
	result := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			result = append(result, line)
		}
	}
	return result
}
