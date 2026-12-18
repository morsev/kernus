package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/morsev/kernus/internal/docker"
)

// DockerListOptions configures which containers are listed for preflight count and metric collection.
// By default only running containers are included (equivalent to docker ps), so stopped/exited
// containers do not count against plan limits.
type DockerListOptions struct {
	// AllContainers lists stopped and exited containers too (docker ps -a).
	AllContainers bool
	// NamePrefixes: if non-empty, only containers whose display name starts with one of these strings
	// (after stripping a leading "/") are included.
	NamePrefixes []string
	// ExcludeNames: container names (exact match or prefix) excluded from monitoring.
	ExcludeNames []string
}

type Collector struct {
	cli             *client.Client
	hostMemoryTotal uint64
	list            DockerListOptions
}

func NewCollector(dockerHost string, list DockerListOptions) (*Collector, error) {
	opts := []client.Opt{client.FromEnv, client.WithAPIVersionNegotiation()}
	if strings.TrimSpace(dockerHost) != "" {
		opts = append(opts, client.WithHost(strings.TrimSpace(dockerHost)))
	}

	cli, err := client.NewClientWithOpts(opts...)
	if err != nil {
		return nil, fmt.Errorf("cannot create Docker client: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := cli.Ping(ctx); err != nil {
		_ = cli.Close()
		return nil, fmt.Errorf("cannot connect to Docker daemon: %w", err)
	}

	var hostMemTotal uint64
	if info, err := cli.Info(ctx); err == nil && info.MemTotal > 0 {
		hostMemTotal = uint64(info.MemTotal)
	} else {
		hostMemTotal = readHostMemoryTotal()
	}

	return &Collector{cli: cli, hostMemoryTotal: hostMemTotal, list: list}, nil
}

func firstContainerName(ct types.Container) string {
	if len(ct.Names) == 0 {
		return ""
	}
	return strings.TrimPrefix(ct.Names[0], "/")
}

func matchesNamePrefix(name string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return true
	}
	for _, p := range prefixes {
		if p != "" && strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func isExcludedName(name string, excluded []string) bool {
	for _, ex := range excluded {
		ex = strings.TrimSpace(ex)
		if ex != "" && (name == ex || strings.HasPrefix(name, ex)) {
			return true
		}
	}
	return false
}

func isIgnoredByLabel(labels map[string]string) bool {
	if len(labels) == 0 {
		return false
	}
	v := strings.TrimSpace(labels["kernus.ignore"])
	return v == "1" || strings.EqualFold(v, "true")
}

func (c *Collector) filterListed(containers []types.Container) []types.Container {
	out := make([]types.Container, 0, len(containers))
	for _, ct := range containers {
		if isIgnoredByLabel(ct.Labels) {
			continue
		}
		name := firstContainerName(ct)
		if isExcludedName(name, c.list.ExcludeNames) {
			continue
		}
		if matchesNamePrefix(name, c.list.NamePrefixes) {
			out = append(out, ct)
		}
	}
	return out
}

func (c *Collector) Close() error {
	if c.cli == nil {
		return nil
	}
	return c.cli.Close()
}

func (c *Collector) CountContainers(ctx context.Context) (int, error) {
	containers, err := c.cli.ContainerList(ctx, container.ListOptions{All: c.list.AllContainers})
	if err != nil {
		return 0, fmt.Errorf("cannot list containers: %w", err)
	}
	containers = c.filterListed(containers)
	return len(containers), nil
}

func (c *Collector) Collect(ctx context.Context) ([]ContainerMetric, error) {
	containers, err := c.cli.ContainerList(ctx, container.ListOptions{All: c.list.AllContainers})
	if err != nil {
		return nil, fmt.Errorf("cannot list containers: %w", err)
	}
	containers = c.filterListed(containers)

	if len(containers) == 0 {
		return []ContainerMetric{}, nil
	}

	// Parallelize per-container inspect+stats with a bounded worker pool (ContainerStats
	// blocks ~1s per container in Docker Engine; parallelizing cuts 20 containers from ~20s to ~2s).
	type slot struct {
		metric ContainerMetric
		ok     bool
	}
	slots := make([]slot, len(containers))
	sem := make(chan struct{}, 10)
	var wg sync.WaitGroup

	for i, ct := range containers {
		wg.Add(1)
		go func(idx int, ct types.Container) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			metric, mErr := c.collectContainerMetric(ctx, ct)
			if mErr == nil {
				slots[idx] = slot{metric: metric, ok: true}
			}
		}(i, ct)
	}
	wg.Wait()

	metrics := make([]ContainerMetric, 0, len(containers))
	for _, s := range slots {
		if s.ok {
			metrics = append(metrics, s.metric)
		}
	}

	// If Docker lists containers but every inspect/stats path failed, returning an empty
	// slice with nil error would make the agent treat all previously seen containers as
	// removed (mass tombstones). That matches daemon overload during prune/restart.
	if len(containers) > 0 && len(metrics) == 0 {
		return nil, fmt.Errorf("listed %d container(s) but failed to collect metrics for all of them (docker may be overloaded)", len(containers))
	}

	return metrics, nil
}

func (c *Collector) collectContainerMetric(ctx context.Context, ct types.Container) (ContainerMetric, error) {
	name := ""
	if len(ct.Names) > 0 {
		name = strings.TrimPrefix(ct.Names[0], "/")
	}

	inspect, err := c.cli.ContainerInspect(ctx, ct.ID)
	if err != nil {
		return ContainerMetric{}, err
	}

	timestamp := time.Now().UTC()
	status := strings.ToLower(strings.TrimSpace(inspect.State.Status))
	if status == "" {
		status = strings.ToLower(strings.TrimSpace(ct.State))
	}
	health := "none"
	if inspect.State.Health != nil {
		h := strings.TrimSpace(inspect.State.Health.Status)
		if h != "" {
			health = h
		}
	}

	restartCount := uint16(65535)
	if inspect.RestartCount >= 0 && inspect.RestartCount < 65535 {
		restartCount = uint16(inspect.RestartCount)
	}

	var startedAt time.Time
	if inspect.State != nil && inspect.State.StartedAt != "" {
		if parsed, pErr := time.Parse(time.RFC3339Nano, inspect.State.StartedAt); pErr == nil {
			startedAt = parsed.UTC()
		}
	}

	metric := ContainerMetric{
		ID:           limitString(ct.ID, 64),
		Name:         limitString(name, 255),
		Status:       status,
		Health:       health,
		RestartCount: restartCount,
		Labels:       ct.Labels,
		StartedAt:    startedAt,
		Timestamp:    timestamp,
	}

	// Capture exit info for non-running containers (exited, dead, stopped)
	if inspect.State != nil && !inspect.State.Running {
		metric.ExitCode = int32(inspect.State.ExitCode)
		metric.OOMKilled = inspect.State.OOMKilled
		metric.ExitReason = ClassifyExitReason(inspect.State.ExitCode, inspect.State.OOMKilled)
	}

	if inspect.State == nil || !inspect.State.Running {
		return metric, nil
	}

	statsResp, err := c.cli.ContainerStats(ctx, ct.ID, false)
	if err != nil {
		return metric, nil
	}
	defer statsResp.Body.Close()

	body, err := io.ReadAll(statsResp.Body)
	if err != nil {
		return metric, nil
	}

	var stats types.StatsJSON
	if err := json.Unmarshal(body, &stats); err != nil {
		return metric, nil
	}

	metric.CPUPercent = float32(calculateCPUPercent(stats))
	metric.MemoryUsed = calculateMemoryUsed(stats)
	metric.MemoryLimit = calculateMemoryLimit(stats, c.hostMemoryTotal)
	metric.NetworkRxBytes, metric.NetworkTxBytes = calculateNetworkIO(stats)

	return metric, nil
}

func calculateCPUPercent(stats types.StatsJSON) float64 {
	cpuDelta := float64(stats.CPUStats.CPUUsage.TotalUsage - stats.PreCPUStats.CPUUsage.TotalUsage)
	systemDelta := float64(stats.CPUStats.SystemUsage - stats.PreCPUStats.SystemUsage)
	if systemDelta <= 0 || cpuDelta < 0 {
		return 0
	}

	numCPUs := float64(stats.CPUStats.OnlineCPUs)
	if numCPUs == 0 {
		numCPUs = float64(len(stats.CPUStats.CPUUsage.PercpuUsage))
	}
	if numCPUs <= 0 {
		numCPUs = 1
	}

	pct := (cpuDelta / systemDelta) * numCPUs * 100.0
	if pct < 0 {
		return 0
	}
	return pct
}

func calculateMemoryUsed(stats types.StatsJSON) uint64 {
	cache := uint64(0)
	if v, ok := stats.MemoryStats.Stats["cache"]; ok {
		cache = v
	}
	if stats.MemoryStats.Usage <= cache {
		return stats.MemoryStats.Usage
	}
	return stats.MemoryStats.Usage - cache
}

func calculateMemoryLimit(stats types.StatsJSON, hostTotal uint64) uint64 {
	limit := stats.MemoryStats.Limit
	// Docker reports the host's total RAM as the limit when no per-container
	// limit is configured. Use hostTotal as the effective ceiling so callers
	// always have a meaningful denominator (avoids 3823 MB / 0 = N/A).
	if hostTotal > 0 && limit == hostTotal {
		return hostTotal
	}
	if limit == 0 && hostTotal > 0 {
		return hostTotal
	}
	return limit
}

func calculateNetworkIO(stats types.StatsJSON) (rxBytes, txBytes uint64) {
	for _, netStats := range stats.Networks {
		rxBytes += netStats.RxBytes
		txBytes += netStats.TxBytes
	}
	return rxBytes, txBytes
}

func readHostMemoryTotal() uint64 {
	if runtime.GOOS != "linux" {
		return 0
	}

	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return 0
		}
		return kb * 1024
	}

	return 0
}

func limitString(v string, max int) string {
	if len(v) <= max {
		return v
	}
	return v[:max]
}

func (c *Collector) GetContainerLogs(ctx context.Context, containerID string, lines int) ([]string, error) {
	tail := fmt.Sprintf("%d", lines)
	reader, err := c.cli.ContainerLogs(ctx, containerID, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       tail,
		Timestamps: true,
	})
	if err != nil {
		return nil, fmt.Errorf("cannot get logs for container %s: %w", limitString(containerID, 12), err)
	}
	defer reader.Close()

	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("cannot read logs: %w", err)
	}

	return docker.ParseDockerLogs(data), nil
}
