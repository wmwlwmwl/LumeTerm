package sshmanager

import (
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

// dockerInspectContainer 只声明更新流程需要保留的字段。
// 编辑容器时 docker create 必须尽量复刻旧容器的完整配置，否则 UI 未覆盖的
// 字段（用户、入口点、资源限制、安全选项等）会被静默重置为镜像默认值。
type dockerInspectContainer struct {
	ID         string `json:"Id"`
	Name       string `json:"Name"`
	Platform   string `json:"Platform"`
	Config     dockerInspectConfig
	HostConfig dockerInspectHostConfig
	Mounts     []dockerInspectMount
	State      struct {
		Running    bool `json:"Running"`
		Restarting bool `json:"Restarting"`
	} `json:"State"`
	Networks struct {
		Networks map[string]dockerInspectNetworkEndpoint `json:"Networks"`
	} `json:"NetworkSettings"`
}

type dockerInspectConfig struct {
	Hostname     string              `json:"Hostname"`
	Domainname   string              `json:"Domainname"`
	User         string              `json:"User"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts"`
	Tty          bool                `json:"Tty"`
	OpenStdin    bool                `json:"OpenStdin"`
	Env          []string            `json:"Env"`
	Cmd          []string            `json:"Cmd"`
	Healthcheck  *dockerHealthcheck  `json:"Healthcheck"`
	ArgsEscaped  bool                `json:"ArgsEscaped"`
	Image        string              `json:"Image"`
	Volumes      map[string]struct{} `json:"Volumes"`
	WorkingDir   string              `json:"WorkingDir"`
	Entrypoint   []string            `json:"Entrypoint"`
	Labels       map[string]string   `json:"Labels"`
	StopSignal   string              `json:"StopSignal"`
	StopTimeout  *int                `json:"StopTimeout"`
	MacAddress   string              `json:"MacAddress"`
}

type dockerHealthcheck struct {
	Test          []string `json:"Test"`
	Interval      int64    `json:"Interval"`
	Timeout       int64    `json:"Timeout"`
	StartPeriod   int64    `json:"StartPeriod"`
	StartInterval int64    `json:"StartInterval"`
	Retries       int      `json:"Retries"`
}

func dockerHealthcheckIsExecForm(health *dockerHealthcheck) bool {
	return health != nil && len(health.Test) > 0 && strings.EqualFold(strings.TrimSpace(health.Test[0]), "CMD")
}

func dockerStringSlicesEqual(left []string, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// dockerHealthcheckCanInheritExecTest 判断容器的 exec 健康检查 Test 是否与镜像
// 一致、只有间隔/重试等字段被覆盖。Docker daemon 会把 nil Test 回填成镜像值，
// 因此可以只传这些字段，保留 exec 形式而不依赖容器内的 /bin/sh。
func dockerHealthcheckCanInheritExecTest(containerHealth *dockerHealthcheck, imageHealth *dockerHealthcheck) bool {
	if !dockerHealthcheckIsExecForm(containerHealth) || imageHealth == nil ||
		!dockerStringSlicesEqual(containerHealth.Test, imageHealth.Test) {
		return false
	}
	// CLI 不传的时间字段会被 daemon 从镜像回填，无法表达“容器显式设为 0”。
	// 若容器为 0 而镜像非 0，就只能拒绝，不能假装可以部分继承。
	for _, pair := range [][2]int64{
		{containerHealth.Interval, imageHealth.Interval},
		{containerHealth.Timeout, imageHealth.Timeout},
		{containerHealth.StartPeriod, imageHealth.StartPeriod},
		{containerHealth.StartInterval, imageHealth.StartInterval},
	} {
		if pair[0] < 0 || (pair[0] == 0 && pair[1] != 0) {
			return false
		}
	}
	return containerHealth.Retries >= 0 && (containerHealth.Retries != 0 || imageHealth.Retries == 0)
}

// parseDockerImageHealthcheckOutput 解析 image inspect 的 "<Id>|<Healthcheck JSON>" 输出。
func parseDockerImageHealthcheckOutput(output string) (string, *dockerHealthcheck, error) {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return "", nil, fmt.Errorf("镜像健康检查输出为空")
	}
	separator := strings.IndexByte(trimmed, '|')
	if separator <= 0 {
		return "", nil, fmt.Errorf("解析镜像健康检查失败: 缺少镜像 ID")
	}
	imageID := strings.TrimSpace(trimmed[:separator])
	if imageID == "" || strings.ContainsAny(imageID, " \t\r\n") {
		return "", nil, fmt.Errorf("解析镜像健康检查失败: 镜像 ID 非法")
	}
	payload := strings.TrimSpace(trimmed[separator+1:])
	if payload == "" {
		return "", nil, fmt.Errorf("镜像健康检查输出为空")
	}
	var health *dockerHealthcheck
	if err := json.Unmarshal([]byte(payload), &health); err != nil {
		return "", nil, fmt.Errorf("解析镜像健康检查失败: %w", err)
	}
	return imageID, health, nil
}

func (m *SSHManager) dockerImageHealthcheck(sessionID string, engine containerEngine, imageRef string) (string, *dockerHealthcheck, error) {
	normalized, err := validateDockerImage(imageRef)
	if err != nil {
		return "", nil, err
	}
	output, err := m.runDockerWithEngine(sessionID, engine, []string{"image", "inspect", "--format", "{{.Id}}|{{json .Config.Healthcheck}}", normalized}, dockerActionTimeout)
	if err != nil {
		return "", nil, fmt.Errorf("%s", dockerErrorMessage(output, err))
	}
	return parseDockerImageHealthcheckOutput(output)
}

// dockerDefaultMaskedPaths / dockerDefaultReadonlyPaths 覆盖 Docker 20.10+
// 到当前版本的内置默认值。docker CLI 没有设置 MaskedPaths/ReadonlyPaths 的
// 参数；只有认出是 daemon 默认值时才能安全地省略。
var dockerDefaultMaskedPaths = map[string]bool{
	// true 表示从 Docker 19.03 起所有 daemon 都会屏蔽的基础路径。
	"/proc/acpi":          true,
	"/proc/asound":        true,
	"/proc/kcore":         true,
	"/proc/keys":          true,
	"/proc/latency_stats": true,
	"/proc/sched_debug":   true,
	"/proc/scsi":          true,
	"/proc/timer_list":    true,
	"/proc/timer_stats":   true,
	"/sys/firmware":       true,
	// false 表示后续版本新增的默认项；允许出现，但只接受完整组合。
	"/proc/interrupts":              false,
	"/sys/devices/virtual/powercap": false,
}

var dockerDefaultReadonlyPaths = map[string]struct{}{
	"/proc/bus":           {},
	"/proc/fs":            {},
	"/proc/irq":           {},
	"/proc/sys":           {},
	"/proc/sysrq-trigger": {},
}

func dockerDefaultThermalPath(path string) bool {
	// 新版 daemon 会按宿主 CPU 数量追加 thermal_throttle 屏蔽路径。
	const prefix = "/sys/devices/system/cpu/cpu"
	const suffix = "/thermal_throttle"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	cpu := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	if cpu == "" {
		return false
	}
	for _, r := range cpu {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func dockerSystemPathsAreDefault(masked []string, readonly []string) bool {
	if len(masked) == 0 || len(readonly) == 0 {
		return false
	}
	present := make(map[string]struct{}, len(masked))
	hasThermal := false
	for _, item := range masked {
		if _, ok := dockerDefaultMaskedPaths[item]; !ok {
			if !dockerDefaultThermalPath(item) {
				return false
			}
			hasThermal = true
		}
		present[item] = struct{}{}
	}
	for required, base := range dockerDefaultMaskedPaths {
		if !base {
			continue
		}
		if _, ok := present[required]; !ok {
			return false
		}
	}
	_, hasPowercap := present["/sys/devices/virtual/powercap"]
	_, hasInterrupts := present["/proc/interrupts"]
	// 已知的完整组合：基础 10 项；基础 10 项 + powercap；基础 10 项 + powercap
	// + interrupts（+ 任意 thermal_throttle）。基础项之外的子集不是任何版本的默认值。
	if hasThermal && !hasInterrupts {
		return false
	}
	if hasInterrupts && !hasPowercap {
		return false
	}
	for _, item := range readonly {
		if _, ok := dockerDefaultReadonlyPaths[item]; !ok {
			return false
		}
	}
	if len(readonly) < len(dockerDefaultReadonlyPaths) {
		return false
	}
	for required := range dockerDefaultReadonlyPaths {
		found := false
		for _, item := range readonly {
			if item == required {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

type dockerInspectHostConfig struct {
	Binds         []string                              `json:"Binds"`
	NetworkMode   string                                `json:"NetworkMode"`
	PortBindings  map[string][]dockerInspectPortBinding `json:"PortBindings"`
	RestartPolicy struct {
		Name              string `json:"Name"`
		MaximumRetryCount int    `json:"MaximumRetryCount"`
	} `json:"RestartPolicy"`
	AutoRemove        bool                  `json:"AutoRemove"`
	VolumeDriver      string                `json:"VolumeDriver"`
	VolumesFrom       []string              `json:"VolumesFrom"`
	CapAdd            []string              `json:"CapAdd"`
	CapDrop           []string              `json:"CapDrop"`
	DNS               []string              `json:"Dns"`
	DNSOptions        []string              `json:"DnsOptions"`
	DNSSearch         []string              `json:"DnsSearch"`
	ExtraHosts        []string              `json:"ExtraHosts"`
	GroupAdd          []string              `json:"GroupAdd"`
	IpcMode           string                `json:"IpcMode"`
	CgroupnsMode      string                `json:"CgroupnsMode"`
	PidMode           string                `json:"PidMode"`
	UTSMode           string                `json:"UTSMode"`
	UsernsMode        string                `json:"UsernsMode"`
	ShmSize           int64                 `json:"ShmSize"`
	Sysctls           map[string]string     `json:"Sysctls"`
	Runtime           string                `json:"Runtime"`
	Isolation         string                `json:"Isolation"`
	CgroupParent      string                `json:"CgroupParent"`
	Memory            int64                 `json:"Memory"`
	MemorySwap        int64                 `json:"MemorySwap"`
	MemoryReservation int64                 `json:"MemoryReservation"`
	MemorySwappiness  *int64                `json:"MemorySwappiness"`
	NanoCpus          int64                 `json:"NanoCpus"`
	CPUShares         int64                 `json:"CpuShares"`
	CPUQuota          int64                 `json:"CpuQuota"`
	CPUPeriod         int64                 `json:"CpuPeriod"`
	CpusetCpus        string                `json:"CpusetCpus"`
	CpusetMems        string                `json:"CpusetMems"`
	BlkioWeight       int                   `json:"BlkioWeight"`
	OomScoreAdj       int                   `json:"OomScoreAdj"`
	OomKillDisable    *bool                 `json:"OomKillDisable"`
	PidsLimit         *int64                `json:"PidsLimit"`
	Ulimits           []dockerInspectUlimit `json:"Ulimits"`
	Devices           []dockerInspectDevice `json:"Devices"`
	SecurityOpt       []string              `json:"SecurityOpt"`
	StorageOpt        map[string]string     `json:"StorageOpt"`
	Tmpfs             map[string]string     `json:"Tmpfs"`
	LogConfig         struct {
		Type   string            `json:"Type"`
		Config map[string]string `json:"Config"`
	} `json:"LogConfig"`
	MaskedPaths          []string          `json:"MaskedPaths"`
	ReadonlyPaths        []string          `json:"ReadonlyPaths"`
	Links                []string          `json:"Links"`
	Init                 *bool             `json:"Init"`
	Privileged           bool              `json:"Privileged"`
	ReadonlyRootfs       bool              `json:"ReadonlyRootfs"`
	PublishAllPorts      bool              `json:"PublishAllPorts"`
	Mounts               []json.RawMessage `json:"Mounts"`
	DeviceRequests       []json.RawMessage `json:"DeviceRequests"`
	DeviceCgroupRules    []string          `json:"DeviceCgroupRules"`
	BlkioWeightDevice    []json.RawMessage `json:"BlkioWeightDevice"`
	BlkioDeviceReadBps   []json.RawMessage `json:"BlkioDeviceReadBps"`
	BlkioDeviceWriteBps  []json.RawMessage `json:"BlkioDeviceWriteBps"`
	BlkioDeviceReadIOps  []json.RawMessage `json:"BlkioDeviceReadIOps"`
	BlkioDeviceWriteIOps []json.RawMessage `json:"BlkioDeviceWriteIOps"`
	CPUCount             int64             `json:"CpuCount"`
	CPUPercent           int64             `json:"CpuPercent"`
}

type dockerInspectPortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

type dockerInspectUlimit struct {
	Name string `json:"Name"`
	Soft int64  `json:"Soft"`
	Hard int64  `json:"Hard"`
}

type dockerInspectDevice struct {
	PathOnHost        string `json:"PathOnHost"`
	PathInContainer   string `json:"PathInContainer"`
	CgroupPermissions string `json:"CgroupPermissions"`
}

type dockerInspectMount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	RW          bool   `json:"RW"`
}

type dockerInspectNetworkEndpoint struct {
	Aliases     []string `json:"Aliases"`
	IPAddress   string   `json:"IPAddress"`
	IPv6Address string   `json:"IPv6Address"`
	Links       []string `json:"Links"`
	GwPriority  int      `json:"GwPriority"`
	IPAMConfig  *struct {
		IPv4Address string `json:"IPv4Address"`
		IPv6Address string `json:"IPv6Address"`
	} `json:"IPAMConfig"`
}

func parseDockerInspectContainer(output string) (dockerInspectContainer, error) {
	trimmed := strings.TrimSpace(output)
	start := strings.IndexByte(trimmed, '[')
	end := strings.LastIndexByte(trimmed, ']')
	if start < 0 || end <= start {
		return dockerInspectContainer{}, fmt.Errorf("无法解析容器详情")
	}
	var items []dockerInspectContainer
	if err := json.Unmarshal([]byte(trimmed[start:end+1]), &items); err != nil {
		return dockerInspectContainer{}, fmt.Errorf("解析容器详情失败: %w", err)
	}
	if len(items) == 0 {
		return dockerInspectContainer{}, fmt.Errorf("容器详情为空")
	}
	return items[0], nil
}

func dockerShortContainerID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func dockerNetworkModeIsSpecial(mode string) bool {
	mode = strings.TrimSpace(mode)
	return mode == "host" || mode == "none" || strings.HasPrefix(mode, "container:")
}

// resolveDockerUpdateHostname 处理共享网络命名空间容器的主机名：
// Docker 会把目标容器的主机名写进 Config.Hostname，重建时只能省略这个继承值；
// 用户显式改写的值必须在停止/改名旧容器之前拒绝。
func resolveDockerUpdateHostname(inspect dockerInspectContainer, spec *DockerContainerSpec, primaryNetwork string) error {
	if spec == nil || !strings.HasPrefix(strings.TrimSpace(primaryNetwork), "container:") {
		return nil
	}
	hostname := strings.TrimSpace(spec.Hostname)
	if hostname == "" {
		return nil
	}
	oldMode := strings.TrimSpace(inspect.HostConfig.NetworkMode)
	inherited := strings.TrimSpace(inspect.Config.Hostname)
	if oldMode != strings.TrimSpace(primaryNetwork) || hostname != inherited {
		return fmt.Errorf("共享网络命名空间的容器不能自定义主机名，已取消更新")
	}
	spec.Hostname = ""
	return nil
}

func dockerInspectNetworkNames(inspect dockerInspectContainer) []string {
	names := make([]string, 0, len(inspect.Networks.Networks))
	for name := range inspect.Networks.Networks {
		if name != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

type dockerNetworkAttachment struct {
	Network    string
	Aliases    []string
	IPv4       string
	IPv6       string
	Links      []string
	GwPriority int
}

type dockerUpdatePlan struct {
	PrimaryNetwork    string
	PrimaryGwPriority int
	ExtraNetworks     []dockerNetworkAttachment
}

func planDockerUpdateNetwork(inspect dockerInspectContainer, spec DockerContainerSpec) (dockerUpdatePlan, error) {
	plan := dockerUpdatePlan{PrimaryNetwork: strings.TrimSpace(spec.Network)}
	oldMode := strings.TrimSpace(inspect.HostConfig.NetworkMode)
	requestedMode := strings.TrimSpace(spec.NetworkMode)
	switch {
	case dockerNetworkModeIsSpecial(requestedMode):
		// host/none/container:* 的 NetworkSettings.Networks 可能镜像目标容器的网络，
		// 必须优先于下拉框回填的普通网络名。
		plan.PrimaryNetwork = requestedMode
	case requestedMode == "" && plan.PrimaryNetwork == "" && dockerNetworkModeIsSpecial(oldMode):
		// 旧客户端没有传 networkMode 时仍保留特殊网络模式，避免回落到 bridge。
		plan.PrimaryNetwork = oldMode
	}
	if !dockerNetworkModeIsSpecial(requestedMode) && requestedMode != "" && requestedMode != "default" {
		if _, ok := inspect.Networks.Networks[requestedMode]; ok {
			// 多网络容器以 HostConfig.NetworkMode 指向的网络为真正的默认网络，
			// 不能被前端按 JSON 键顺序取到的第一个网络覆盖。
			plan.PrimaryNetwork = requestedMode
		}
	}
	if dockerNetworkModeIsSpecial(plan.PrimaryNetwork) {
		if strings.TrimSpace(spec.StaticIP) != "" || strings.TrimSpace(spec.StaticIPv6) != "" {
			return plan, fmt.Errorf("特殊网络模式不能指定静态 IP")
		}
		return plan, nil
	}
	if dockerNetworkModeIsSpecial(oldMode) {
		// container:/host/none 的 NetworkSettings 可能是镜像/特殊布局，
		// 用户切换为普通网络时不能把其中的端点误当成 extra 网络重连。
		return plan, nil
	}
	if plan.PrimaryNetwork != "" {
		if endpoint, ok := inspect.Networks.Networks[plan.PrimaryNetwork]; ok {
			plan.PrimaryGwPriority = endpoint.GwPriority
		}
	}
	oldNames := dockerInspectNetworkNames(inspect)
	for _, name := range oldNames {
		if plan.PrimaryNetwork != "" && name == plan.PrimaryNetwork {
			continue
		}
		if plan.PrimaryNetwork == "" && name == "bridge" {
			// create 不带 --network 时本身就在默认 bridge 上，避免重复连接。
			continue
		}
		endpoint := inspect.Networks.Networks[name]
		attachment := dockerNetworkAttachment{
			Network: name,
			Aliases: append([]string(nil), endpoint.Aliases...),
			Links:   append([]string(nil), endpoint.Links...),
		}
		if endpoint.IPAMConfig != nil {
			attachment.IPv4 = strings.TrimSpace(endpoint.IPAMConfig.IPv4Address)
			attachment.IPv6 = strings.TrimSpace(endpoint.IPAMConfig.IPv6Address)
		}
		attachment.GwPriority = endpoint.GwPriority
		plan.ExtraNetworks = append(plan.ExtraNetworks, attachment)
	}
	return plan, nil
}

func (m *SSHManager) connectDockerUpdateNetworks(sessionID string, engine containerEngine, containerID string, plan dockerUpdatePlan) error {
	if containerID == "" || len(plan.ExtraNetworks) == 0 {
		return nil
	}
	for _, attachment := range plan.ExtraNetworks {
		args := []string{"network", "connect"}
		for _, alias := range attachment.Aliases {
			alias = strings.TrimSpace(alias)
			if alias == "" {
				continue
			}
			args = append(args, "--alias", alias)
		}
		for _, link := range attachment.Links {
			if strings.TrimSpace(link) == "" {
				continue
			}
			args = append(args, "--link", link)
		}
		if attachment.IPv4 != "" {
			args = append(args, "--ip", attachment.IPv4)
		}
		if attachment.IPv6 != "" {
			args = append(args, "--ip6", attachment.IPv6)
		}
		if attachment.GwPriority != 0 {
			args = append(args, "--gw-priority", strconv.Itoa(attachment.GwPriority))
		}
		args = append(args, attachment.Network, containerID)
		output, err := m.runDockerWithEngine(sessionID, engine, args, dockerActionTimeout)
		if err != nil {
			return fmt.Errorf("连接原网络 %s 失败: %s", attachment.Network, dockerErrorMessage(output, err))
		}
	}
	return nil
}

// dockerUpdateNetworkNames 返回更新后需要实际存在的普通网络名，特殊网络模式不查网络表。
func dockerUpdateNetworkNames(plan dockerUpdatePlan) []string {
	seen := map[string]struct{}{}
	names := make([]string, 0, len(plan.ExtraNetworks)+1)
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || name == "default" || dockerNetworkModeIsSpecial(name) {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	add(plan.PrimaryNetwork)
	for _, attachment := range plan.ExtraNetworks {
		add(attachment.Network)
	}
	sort.Strings(names)
	return names
}

func dockerFormatDuration(value int64) string {
	if value <= 0 {
		return ""
	}
	return time.Duration(value).String()
}

func dockerFormatCpus(nanoCPUs int64) string {
	if nanoCPUs <= 0 {
		return ""
	}
	return strconv.FormatFloat(float64(nanoCPUs)/1e9, 'f', -1, 64)
}

func dockerSpecHasPublishedPort(spec DockerContainerSpec, exposed string) bool {
	containerPort, protocol, ok := strings.Cut(exposed, "/")
	if !ok || protocol == "" {
		protocol = "tcp"
	}
	for _, port := range spec.Ports {
		if strconv.Itoa(port.Container) != containerPort {
			continue
		}
		specProtocol := strings.ToLower(strings.TrimSpace(port.Protocol))
		if specProtocol == "" {
			specProtocol = "tcp"
		}
		if specProtocol == strings.ToLower(protocol) {
			return true
		}
	}
	return false
}

func dockerParseBind(bind string) (host string, container string, mode string, ok bool) {
	parts := strings.SplitN(bind, ":", 3)
	if len(parts) < 2 {
		return "", "", "", false
	}
	host = parts[0]
	container = parts[1]
	mode = "rw"
	if len(parts) == 3 {
		for _, option := range strings.Split(parts[2], ",") {
			option = strings.TrimSpace(option)
			if option == "ro" || option == "rw" {
				mode = option
				break
			}
		}
	}
	if host == "" || container == "" {
		return "", "", "", false
	}
	return host, container, mode, true
}

func dockerBindExtraOptions(bind string) []string {
	parts := strings.SplitN(bind, ":", 3)
	if len(parts) < 3 {
		return nil
	}
	options := make([]string, 0)
	for _, option := range strings.Split(parts[2], ",") {
		option = strings.TrimSpace(option)
		if option == "" || option == "ro" || option == "rw" {
			continue
		}
		options = append(options, option)
	}
	return options
}

// dockerMountsAreSimplyRebuildable 判断 --mount 长语法挂载是否等价于普通 -v：
// 简单 bind/volume 无额外选项时，前端已经通过顶层 Mounts 生成 spec.Volumes，
// 可以直接重建；带传播模式、nocopy、subpath、tmpfs 选项等情况则明确拒绝。
func dockerMountsAreSimplyRebuildable(mounts []json.RawMessage) bool {
	type bindOptions struct {
		Propagation            string `json:"Propagation"`
		NonRecursive           bool   `json:"NonRecursive"`
		ReadOnlyNonRecursive   bool   `json:"ReadOnlyNonRecursive"`
		ReadOnlyForceRecursive bool   `json:"ReadOnlyForceRecursive"`
		CreateMountpoint       bool   `json:"CreateMountpoint"`
	}
	type volumeOptions struct {
		NoCopy       bool              `json:"NoCopy"`
		Labels       map[string]string `json:"Labels"`
		DriverConfig *struct {
			Name    string            `json:"Name"`
			Options map[string]string `json:"Options"`
		} `json:"DriverConfig"`
		Subpath string `json:"Subpath"`
	}
	for _, raw := range mounts {
		var mount struct {
			Type          string          `json:"Type"`
			Consistency   string          `json:"Consistency"`
			BindOptions   *bindOptions    `json:"BindOptions"`
			VolumeOptions *volumeOptions  `json:"VolumeOptions"`
			TmpfsOptions  json.RawMessage `json:"TmpfsOptions"`
		}
		if err := json.Unmarshal(raw, &mount); err != nil {
			return false
		}
		if mount.Consistency != "" && mount.Consistency != "default" {
			return false
		}
		if len(mount.TmpfsOptions) > 0 && string(mount.TmpfsOptions) != "null" {
			return false
		}
		switch mount.Type {
		case "bind":
			if mount.BindOptions != nil {
				options := mount.BindOptions
				if options.Propagation != "" && options.Propagation != "rprivate" {
					return false
				}
				if options.NonRecursive || options.ReadOnlyNonRecursive || options.ReadOnlyForceRecursive || options.CreateMountpoint {
					return false
				}
			}
		case "volume":
			if mount.VolumeOptions != nil {
				options := mount.VolumeOptions
				if options.NoCopy || len(options.Labels) > 0 || options.Subpath != "" {
					return false
				}
				if options.DriverConfig != nil && (options.DriverConfig.Name != "" || len(options.DriverConfig.Options) > 0) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

// dockerPreservedCreateArgs 返回旧容器中 UI 未建模的 create 参数，并消费掉
// 可以原样保留的 Binds。遇到无法无损复刻的配置时返回错误，避免静默丢配置。
func dockerPreservedCreateArgs(inspect dockerInspectContainer, spec *DockerContainerSpec) ([]string, error) {
	host := inspect.HostConfig
	config := inspect.Config
	if len(host.DeviceRequests) > 0 {
		return nil, fmt.Errorf("容器使用 GPU/设备请求（DeviceRequests），当前编辑流程无法无损保留，请使用 docker 命令重建")
	}
	if len(host.Mounts) > 0 && !dockerMountsAreSimplyRebuildable(host.Mounts) {
		return nil, fmt.Errorf("容器使用 --mount 长语法挂载，当前编辑流程无法无损保留挂载选项，请使用 docker 命令重建")
	}
	if config.ArgsEscaped {
		return nil, fmt.Errorf("容器使用 Windows 参数转义（ArgsEscaped），当前编辑流程不支持")
	}
	if host.CPUCount > 0 || host.CPUPercent > 0 {
		return nil, fmt.Errorf("容器使用 Windows CPU 配置，当前编辑流程不支持")
	}
	if len(host.BlkioDeviceReadBps) > 0 || len(host.BlkioDeviceWriteBps) > 0 ||
		len(host.BlkioDeviceReadIOps) > 0 || len(host.BlkioDeviceWriteIOps) > 0 || len(host.BlkioWeightDevice) > 0 {
		return nil, fmt.Errorf("容器使用块设备限速配置，当前编辑流程无法无损保留，请使用 docker 命令重建")
	}
	if !host.Privileged && !spec.Privileged {
		// JSON null 表示沿用 daemon 默认值，[] 表示显式关闭默认屏蔽
		// （即 --security-opt systempaths=unconfined），其余情况必须是可识别
		// 的 daemon 默认列表，否则 docker CLI 无法无损复刻。
		// 任一旧配置或新配置为 privileged 时这些字段都不生效，无需保留/限制。
		switch {
		case host.MaskedPaths == nil && host.ReadonlyPaths == nil:
		case host.MaskedPaths != nil && host.ReadonlyPaths != nil &&
			len(host.MaskedPaths) == 0 && len(host.ReadonlyPaths) == 0:
		case dockerSystemPathsAreDefault(host.MaskedPaths, host.ReadonlyPaths):
		default:
			return nil, fmt.Errorf("容器自定义了 MaskedPaths/ReadonlyPaths，docker CLI 无法无损保留，请使用 docker 命令重建")
		}
	}
	if dockerHealthcheckIsExecForm(config.Healthcheck) {
		return nil, fmt.Errorf("容器使用 exec 形式的健康检查（CMD），docker CLI 无法无损保留，请使用 docker 命令重建")
	}

	args := make([]string, 0, 64)
	appendFlag := func(name string, value string) {
		if strings.TrimSpace(value) != "" {
			args = append(args, name, value)
		}
	}
	if platform := strings.TrimSpace(inspect.Platform); strings.Contains(platform, "/") {
		args = append(args, "--platform", platform)
	}

	if config.User != "" {
		appendFlag("--user", config.User)
	}
	if config.WorkingDir != "" {
		appendFlag("--workdir", config.WorkingDir)
	}
	if config.Domainname != "" {
		appendFlag("--domainname", config.Domainname)
	}
	if config.MacAddress != "" {
		appendFlag("--mac-address", config.MacAddress)
	}
	if config.StopSignal != "" {
		appendFlag("--stop-signal", config.StopSignal)
	}
	if config.StopTimeout != nil {
		args = append(args, "--stop-timeout", strconv.Itoa(*config.StopTimeout))
	}
	if config.Healthcheck != nil {
		health := config.Healthcheck
		if len(health.Test) > 0 && strings.EqualFold(strings.TrimSpace(health.Test[0]), "NONE") {
			args = append(args, "--no-healthcheck")
		} else {
			// Test 为空表示 Test 从镜像继承，只覆盖间隔/重试等字段。
			command := ""
			if len(health.Test) > 1 {
				command = strings.Join(health.Test[1:], " ")
			}
			if command != "" {
				args = append(args, "--health-cmd", command)
			}
			if value := dockerFormatDuration(health.Interval); value != "" {
				args = append(args, "--health-interval", value)
			}
			if value := dockerFormatDuration(health.Timeout); value != "" {
				args = append(args, "--health-timeout", value)
			}
			if value := dockerFormatDuration(health.StartPeriod); value != "" {
				args = append(args, "--health-start-period", value)
			}
			if value := dockerFormatDuration(health.StartInterval); value != "" {
				args = append(args, "--health-start-interval", value)
			}
			if health.Retries > 0 {
				args = append(args, "--health-retries", strconv.Itoa(health.Retries))
			}
		}
	}

	exposedPorts := make([]string, 0, len(config.ExposedPorts))
	for port := range config.ExposedPorts {
		if port == "" || dockerSpecHasPublishedPort(*spec, port) {
			continue
		}
		exposedPorts = append(exposedPorts, port)
	}
	sort.Strings(exposedPorts)
	for _, port := range exposedPorts {
		args = append(args, "--expose", port)
	}

	for _, capability := range host.CapAdd {
		appendFlag("--cap-add", capability)
	}
	for _, capability := range host.CapDrop {
		appendFlag("--cap-drop", capability)
	}
	for _, option := range host.SecurityOpt {
		// 该选项只由 docker CLI 解析：CLI 会把它剥掉并清空 MaskedPaths/ReadonlyPaths。
		// inspect 里若还留着它，说明是通过 API 写入且未生效；直接透传会在重建时
		// 被 CLI 重新解释，反而把原本受默认屏蔽的容器改成 unconfined。
		if option == "systempaths=unconfined" {
			continue
		}
		appendFlag("--security-opt", option)
	}
	if !host.Privileged && !spec.Privileged && host.MaskedPaths != nil && host.ReadonlyPaths != nil &&
		len(host.MaskedPaths) == 0 && len(host.ReadonlyPaths) == 0 {
		// docker CLI 只能通过该选项表达“清空 daemon 默认屏蔽路径”。
		args = append(args, "--security-opt", "systempaths=unconfined")
	}
	if host.Memory > 0 {
		args = append(args, "--memory", strconv.FormatInt(host.Memory, 10))
	}
	if host.MemorySwap != 0 {
		args = append(args, "--memory-swap", strconv.FormatInt(host.MemorySwap, 10))
	}
	if host.MemoryReservation > 0 {
		args = append(args, "--memory-reservation", strconv.FormatInt(host.MemoryReservation, 10))
	}
	if host.MemorySwappiness != nil {
		args = append(args, "--memory-swappiness", strconv.FormatInt(*host.MemorySwappiness, 10))
	}
	if value := dockerFormatCpus(host.NanoCpus); value != "" {
		args = append(args, "--cpus", value)
	} else {
		if host.CPUQuota > 0 {
			args = append(args, "--cpu-quota", strconv.FormatInt(host.CPUQuota, 10))
		}
		if host.CPUPeriod > 0 {
			args = append(args, "--cpu-period", strconv.FormatInt(host.CPUPeriod, 10))
		}
	}
	if host.CPUShares > 0 {
		args = append(args, "--cpu-shares", strconv.FormatInt(host.CPUShares, 10))
	}
	if host.CpusetCpus != "" {
		args = append(args, "--cpuset-cpus", host.CpusetCpus)
	}
	if host.CpusetMems != "" {
		args = append(args, "--cpuset-mems", host.CpusetMems)
	}
	if host.BlkioWeight > 0 {
		args = append(args, "--blkio-weight", strconv.Itoa(host.BlkioWeight))
	}
	if host.OomScoreAdj != 0 {
		args = append(args, "--oom-score-adj", strconv.Itoa(host.OomScoreAdj))
	}
	if host.OomKillDisable != nil && *host.OomKillDisable {
		args = append(args, "--oom-kill-disable")
	}
	if host.PidsLimit != nil {
		args = append(args, "--pids-limit", strconv.FormatInt(*host.PidsLimit, 10))
	}
	if host.ShmSize > 0 {
		args = append(args, "--shm-size", strconv.FormatInt(host.ShmSize, 10))
	}
	for _, rule := range host.DeviceCgroupRules {
		appendFlag("--device-cgroup-rule", rule)
	}
	for _, driverOpt := range sortedDockerMapKeys(host.StorageOpt) {
		args = append(args, "--storage-opt", driverOpt+"="+host.StorageOpt[driverOpt])
	}
	for _, path := range sortedDockerMapKeys(host.Tmpfs) {
		value := path
		if options := strings.TrimSpace(host.Tmpfs[path]); options != "" {
			value += ":" + options
		}
		args = append(args, "--tmpfs", value)
	}
	for _, key := range sortedDockerMapKeys(host.Sysctls) {
		args = append(args, "--sysctl", key+"="+host.Sysctls[key])
	}
	if host.LogConfig.Type != "" {
		args = append(args, "--log-driver", host.LogConfig.Type)
		for _, key := range sortedDockerMapKeys(host.LogConfig.Config) {
			args = append(args, "--log-opt", key+"="+host.LogConfig.Config[key])
		}
	}
	if host.VolumeDriver != "" {
		args = append(args, "--volume-driver", host.VolumeDriver)
	}
	for _, link := range host.Links {
		appendFlag("--link", link)
	}
	for _, option := range host.DNSOptions {
		appendFlag("--dns-option", option)
	}
	for _, search := range host.DNSSearch {
		appendFlag("--dns-search", search)
	}
	for _, group := range host.GroupAdd {
		appendFlag("--group-add", group)
	}
	if host.IpcMode != "" && host.IpcMode != "private" {
		args = append(args, "--ipc", host.IpcMode)
	}
	if host.CgroupnsMode != "" && host.CgroupnsMode != "private" {
		args = append(args, "--cgroupns", host.CgroupnsMode)
	}
	appendFlag("--pid", host.PidMode)
	appendFlag("--uts", host.UTSMode)
	appendFlag("--userns", host.UsernsMode)
	appendFlag("--cgroup-parent", host.CgroupParent)
	appendFlag("--runtime", host.Runtime)
	if host.Isolation != "" && host.Isolation != "default" {
		args = append(args, "--isolation", host.Isolation)
	}
	// HostConfig.Binds 保留 :z/:Z、传播模式等 -v 选项；只有用户未改动该行时
	// 才复用原始字符串，改动过的挂载仍按表单值重新生成。
	remaining := make([]DockerVolumeMountSpec, 0, len(spec.Volumes))
	for _, mount := range spec.Volumes {
		matched := false
		for index, bind := range host.Binds {
			hostPath, containerPath, mode, ok := dockerParseBind(bind)
			if !ok || containerPath != mount.Container {
				continue
			}
			expectedMode := strings.ToLower(strings.TrimSpace(mount.Mode))
			if expectedMode == "" {
				expectedMode = "rw"
			}
			rebuilt := bind
			if hostPath != mount.Host || mode != expectedMode {
				rebuilt = mount.Host + ":" + mount.Container + ":" + expectedMode
				if options := dockerBindExtraOptions(bind); len(options) > 0 {
					rebuilt += "," + strings.Join(options, ",")
				}
			}
			args = append(args, "-v", rebuilt)
			host.Binds = append(host.Binds[:index], host.Binds[index+1:]...)
			matched = true
			break
		}
		if !matched {
			remaining = append(remaining, mount)
		}
	}
	spec.Volumes = remaining
	return args, nil
}

func sortedDockerMapKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func validateDockerStaticIPv6(value string) error {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	ip := net.ParseIP(strings.TrimSpace(value))
	if ip == nil || ip.To4() != nil {
		return fmt.Errorf("静态 IPv6 地址非法")
	}
	return nil
}
