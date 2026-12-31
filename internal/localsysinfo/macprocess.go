package localsysinfo

import (
	"regexp"
	"strconv"
	"strings"
)

// macpsLineRe 匹配 macOS ps -eo pid,pcpu,rss,user,comm,state,etime,lstart,command 的一行。
// comm 可能含空格与括号，不能按空白切列：前 4 列固定无空格，comm 非贪婪匹配到
// state 列，再取 etime、lstart（LC_ALL=C 下形如 "Wed Dec 31 17:00:00 2026"），
// 剩余整段为 command。macOS 输出没有 nlwp 列。cpu 兼容逗号小数点。
var macpsLineRe = regexp.MustCompile(`^\s*(\d+)\s+([\d.,]+)\s+(\d+)\s+(\S+)\s+(.+?)\s+([A-Za-z<+]+)\s+(\d+(?:-\d+)?:\d{2}(?::\d{2})?)\s+([A-Z][a-z]{2}\s+[A-Z][a-z]{2}\s+\d{1,2}\s+\d{2}:\d{2}:\d{2}\s+\d{4})(?:\s+(.*))?$`)

// psLocaleShellPrefix 固定 ps 的数字与日期格式，同时保留原字符集。
const psLocaleShellPrefix = `LC_CTYPE="${LC_ALL:-${LC_CTYPE:-${LANG:-C}}}" LC_NUMERIC=C LC_TIME=C LC_ALL= `

// psLocaleEnv 为直接 exec 的 ps 构造环境变量：只固定 LC_NUMERIC/LC_TIME，
// 把原先生效的字符集传给 LC_CTYPE，并移除优先级更高的 LC_ALL。
func psLocaleEnv(base []string) []string {
	var lcAll, lcCtype, lang string
	for _, kv := range base {
		switch {
		case strings.HasPrefix(kv, "LC_ALL="):
			lcAll = strings.TrimPrefix(kv, "LC_ALL=")
		case strings.HasPrefix(kv, "LC_CTYPE="):
			lcCtype = strings.TrimPrefix(kv, "LC_CTYPE=")
		case strings.HasPrefix(kv, "LANG="):
			lang = strings.TrimPrefix(kv, "LANG=")
		}
	}
	effective := lcAll
	if effective == "" {
		effective = lcCtype
	}
	if effective == "" {
		effective = lang
	}
	if effective == "" {
		effective = "C"
	}
	env := make([]string, 0, len(base)+3)
	for _, kv := range base {
		if strings.HasPrefix(kv, "LC_ALL=") || strings.HasPrefix(kv, "LC_CTYPE=") || strings.HasPrefix(kv, "LC_NUMERIC=") || strings.HasPrefix(kv, "LC_TIME=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "LC_CTYPE="+effective, "LC_NUMERIC=C", "LC_TIME=C")
}

func parseMacProcessListOutput(output string) ([]map[string]interface{}, error) {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	processes := make([]map[string]interface{}, 0, len(lines))
	for _, line := range lines {
		m := macpsLineRe.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		cpu, _ := strconv.ParseFloat(strings.ReplaceAll(m[2], ",", "."), 64)
		rss, _ := strconv.ParseUint(m[3], 10, 64)
		name := strings.TrimSpace(m[5])
		start := strings.Join(strings.Fields(m[8]), " ")
		args := strings.TrimSpace(m[9])
		if args == "" {
			args = name
		}
		location := args
		if index := strings.Index(args, " "); index > 0 {
			location = args[:index]
		}
		processes = append(processes, map[string]interface{}{
			"pid": m[1], "cpu": cpu, "mem": float64(rss) / 1024.0,
			"user": m[4], "name": name, "cmd": args, "loc": location,
			"stat": m[6], "nlwp": 1, "etime": m[7], "start": start,
		})
	}
	return processes, nil
}
