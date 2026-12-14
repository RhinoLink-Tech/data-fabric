// Command metadata-comparison runs an isolated synthetic reference experiment.
// It is not a supported deployment profile or a production benchmark.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference"
	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference/acceptance"
)

type resourceRecord struct {
	Phase    string                     `json:"phase"`
	Snapshot reference.ResourceSnapshot `json:"snapshot"`
}

type measurement struct {
	Components       map[string]uint64 `json:"component_bytes"`
	IncrementalBytes uint64            `json:"gateway_and_metadata_bytes"`
	TotalBytes       uint64            `json:"all_fixture_containers_bytes"`
}

type summary struct {
	FormatVersion               int               `json:"format_version"`
	Backend                     string            `json:"metadata_backend"`
	ServerMode                  string            `json:"server_mode"`
	SourceRevision              string            `json:"source_revision"`
	WorkingTreeDirty            bool              `json:"working_tree_dirty"`
	Image                       string            `json:"gateway_image"`
	ImageID                     string            `json:"gateway_image_id"`
	ImageSizeBytes              uint64            `json:"gateway_image_size_bytes"`
	DockerVersion               string            `json:"docker_server_version"`
	ComposeVersion              string            `json:"compose_version"`
	MySQLImage                  string            `json:"mysql_fixture_image"`
	PostgreSQLImage             string            `json:"postgresql_fixture_image"`
	APIAndSourcesReadyNS        int64             `json:"api_and_sources_ready_ns"`
	MCPReadySinceStartNS        int64             `json:"mcp_ready_since_start_ns"`
	FirstAuthorizedRequestNS    int64             `json:"first_authorized_rest_request_ns"`
	FirstAuthorizedSinceStartNS int64             `json:"first_authorized_rest_since_start_ns"`
	Idle                        measurement       `json:"post_setup_quiescent_sample"`
	ComponentSampledPeaks       map[string]uint64 `json:"component_sampled_peaks_bytes"`
	IncrementalSampledPeak      uint64            `json:"gateway_and_metadata_sampled_peak_bytes"`
	AllContainersSampledPeak    uint64            `json:"all_fixture_containers_sampled_peak_bytes"`
	ResourceSampleCount         int               `json:"resource_sample_count"`
	PeriodicSampleCount         int               `json:"periodic_sample_count"`
	SamplingInterval            string            `json:"sampling_interval"`
	Notes                       string            `json:"notes"`
}

// measureSnapshot identifies roles by Compose service name, and refuses an
// incomplete or unexpected topology rather than reporting a misleading sum.
func measureSnapshot(backend string, snapshot reference.ResourceSnapshot) (measurement, error) {
	if backend != "mysql" && backend != "sqlite" {
		return measurement{}, fmt.Errorf("unsupported metadata backend")
	}
	suffixes := map[string]string{
		"-data-fabric-api-1": "api", "-data-fabric-mcp-1": "mcp",
		"-metadata-db-1": "metadata_mysql", "-sample-source-1": "source_mysql",
		"-sample-postgres-1": "source_postgresql", "-oidc-fixture-1": "issuer",
	}
	values := make(map[string]uint64)
	var total uint64
	for _, container := range snapshot.Containers {
		role := ""
		for suffix, candidate := range suffixes {
			if strings.HasSuffix(container.Name, suffix) {
				role = candidate
				break
			}
		}
		if role == "" {
			return measurement{}, fmt.Errorf("unexpected comparison container")
		}
		if _, exists := values[role]; exists {
			return measurement{}, fmt.Errorf("duplicate comparison container role %s", role)
		}
		values[role] = container.MemoryBytes
		total += container.MemoryBytes
	}
	for _, role := range []string{"api", "mcp", "source_mysql", "source_postgresql", "issuer"} {
		if _, exists := values[role]; !exists {
			return measurement{}, fmt.Errorf("missing comparison container role %s", role)
		}
	}
	_, hasMetadata := values["metadata_mysql"]
	if hasMetadata != (backend == "mysql") {
		return measurement{}, fmt.Errorf("unexpected metadata container for %s", backend)
	}
	if total != snapshot.TotalMemoryBytes {
		return measurement{}, fmt.Errorf("inconsistent container memory total")
	}
	return measurement{Components: values, IncrementalBytes: values["api"] + values["mcp"] + values["metadata_mysql"], TotalBytes: total}, nil
}

func createOutput(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create comparison output %s: %w", path, err)
	}
	return f, nil
}

func inspectImage(ctx context.Context, image string) (map[string]string, error) {
	output, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{json .Config.Labels}}", image).Output()
	if err != nil {
		return nil, fmt.Errorf("inspect prebuilt comparison image: %w", err)
	}
	var labels map[string]string
	if err := json.Unmarshal(output, &labels); err != nil {
		return nil, fmt.Errorf("decode comparison image labels: %w", err)
	}
	if labels["tech.rhinolink.data-fabric.profile"] != "experimental-sqlite-core" {
		return nil, fmt.Errorf("comparison requires the experimental SQLite/Core image")
	}
	return labels, nil
}

type sampleResult struct {
	records []resourceRecord
	err     error
}

func collect(ctx context.Context, env *reference.Environment, stop <-chan struct{}, interval time.Duration) <-chan sampleResult {
	result := make(chan sampleResult, 1)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		var records []resourceRecord
		for {
			select {
			case <-stop:
				result <- sampleResult{records: records}
				return
			case <-ctx.Done():
				result <- sampleResult{records: records, err: ctx.Err()}
				return
			case <-ticker.C:
				snapshot, err := env.CaptureResourceSnapshot(ctx)
				if err != nil {
					result <- sampleResult{records: records, err: fmt.Errorf("sample comparison resources: %w", err)}
					return
				}
				records = append(records, resourceRecord{Phase: "workload", Snapshot: snapshot})
			}
		}
	}()
	return result
}

func runComparison(ctx context.Context, backend, image, prefix string, samples int, interval time.Duration) error {
	if backend != "mysql" && backend != "sqlite" {
		return fmt.Errorf("metadata must be mysql or sqlite")
	}
	if image == "" || prefix == "" || samples < 20 || interval < time.Second || interval > time.Minute {
		return fmt.Errorf("image, output prefix, at least 20 samples, and a 1s-1m sampling interval are required")
	}
	if err := os.MkdirAll(filepath.Dir(prefix), 0o700); err != nil {
		return err
	}
	labels, err := inspectImage(ctx, image)
	if err != nil {
		return err
	}
	options := reference.Options{
		Image: image, NoPull: true, ComparisonMetadata: backend, Output: os.Stderr,
		SessionTTLSeconds: acceptance.SessionTTLSeconds, MaxConcurrentQueriesPerTenant: acceptance.TenantCapacity,
	}
	return reference.Run(ctx, options, func(ctx context.Context, env *reference.Environment) error {
		info := env.RunInfo
		if info.WorkingTreeDirty || labels["org.opencontainers.image.revision"] != info.SourceRevision {
			return fmt.Errorf("comparison image revision must match the clean reference checkout")
		}
		if info.MetadataBackend != backend || info.ServerMode != "debug" || info.FirstAuthorizedSinceStartNS <= 0 {
			return fmt.Errorf("comparison profile or first authorized query was not recorded")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
		idle, err := env.CaptureResourceSnapshot(ctx)
		if err != nil {
			return fmt.Errorf("capture post-setup resources: %w", err)
		}
		records := []resourceRecord{{Phase: "post-setup-quiescent", Snapshot: idle}}
		if _, err := measureSnapshot(backend, idle); err != nil {
			return err
		}
		acceptFile, err := createOutput(prefix + "-acceptance.jsonl")
		if err != nil {
			return err
		}
		taskFile, err := createOutput(prefix + "-tasks.jsonl")
		if err != nil {
			_ = acceptFile.Close()
			return err
		}
		stop := make(chan struct{})
		collected := collect(ctx, env, stop, interval)
		acceptanceErr := acceptance.CheckMetadataComparison(ctx, env, acceptFile)
		var benchmarkErr error
		if acceptanceErr == nil {
			benchmarkErr = acceptance.Benchmark(ctx, env, taskFile, samples)
		}
		close(stop)
		sampled := <-collected
		closeErr := errors.Join(acceptFile.Close(), taskFile.Close())
		records = append(records, sampled.records...)
		final, finalErr := env.CaptureResourceSnapshot(ctx)
		if finalErr == nil {
			records = append(records, resourceRecord{Phase: "after-workload", Snapshot: final})
		}
		resourceFile, resourceErr := createOutput(prefix + "-resources.jsonl")
		if resourceErr == nil {
			encoder := json.NewEncoder(resourceFile)
			for _, record := range records {
				if err := encoder.Encode(record); err != nil {
					resourceErr = err
					break
				}
			}
			resourceErr = errors.Join(resourceErr, resourceFile.Close())
		}
		if err := errors.Join(acceptanceErr, benchmarkErr, sampled.err, closeErr, finalErr, resourceErr); err != nil {
			return err
		}
		if len(sampled.records) == 0 {
			return fmt.Errorf("no workload resource samples captured")
		}
		idleMeasurement, err := measureSnapshot(backend, idle)
		if err != nil {
			return err
		}
		result := summary{
			FormatVersion: 1, Backend: backend, ServerMode: info.ServerMode,
			SourceRevision: info.SourceRevision, WorkingTreeDirty: info.WorkingTreeDirty,
			Image: info.GatewayImage, ImageID: info.GatewayImageID, ImageSizeBytes: info.GatewayImageSizeBytes,
			DockerVersion: info.DockerServerVersion, ComposeVersion: info.ComposeVersion,
			MySQLImage: info.MySQLImage, PostgreSQLImage: info.PostgreSQLImage,
			APIAndSourcesReadyNS: info.APIAndSourcesReadyNS, MCPReadySinceStartNS: info.MCPReadySinceStartNS,
			FirstAuthorizedRequestNS: info.FirstAuthorizedRequestNS, FirstAuthorizedSinceStartNS: info.FirstAuthorizedSinceStartNS,
			Idle: idleMeasurement, ComponentSampledPeaks: make(map[string]uint64),
			ResourceSampleCount: len(records), PeriodicSampleCount: len(sampled.records), SamplingInterval: interval.String(),
			Notes: "Synthetic same-image debug-mode comparison with cached images and disposable fixtures. Docker stats are sampled working-set observations, not process RSS, true peak, capacity, production equivalence, or an SLA. Setup excludes image download/build and human setup. Sources and issuer are separate from gateway-plus-metadata cost.",
		}
		for _, record := range records {
			m, err := measureSnapshot(backend, record.Snapshot)
			if err != nil {
				return err
			}
			for role, bytes := range m.Components {
				if bytes > result.ComponentSampledPeaks[role] {
					result.ComponentSampledPeaks[role] = bytes
				}
			}
			if m.IncrementalBytes > result.IncrementalSampledPeak {
				result.IncrementalSampledPeak = m.IncrementalBytes
			}
			if m.TotalBytes > result.AllContainersSampledPeak {
				result.AllContainersSampledPeak = m.TotalBytes
			}
		}
		summaryFile, err := createOutput(prefix + "-summary.json")
		if err != nil {
			return err
		}
		encoder := json.NewEncoder(summaryFile)
		encoder.SetIndent("", "  ")
		return errors.Join(encoder.Encode(result), summaryFile.Close())
	})
}

func main() {
	backend := flag.String("metadata", "", "experimental metadata backend: mysql or sqlite")
	image := flag.String("image", "", "prebuilt same-revision SQLite/Core image; never pulled")
	prefix := flag.String("output-prefix", "", "new private evidence file prefix")
	samples := flag.Int("samples", 20, "serial samples per task (minimum 20)")
	interval := flag.Duration("sample-interval", 2*time.Second, "Docker stats interval (1s to 1m)")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := runComparison(ctx, *backend, *image, *prefix, *samples, *interval); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
