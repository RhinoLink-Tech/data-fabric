// Command access-check compares two local gateway images in separate
// disposable stacks. It never connects to user-configured endpoints.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference"
	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference/acceptance"
	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference/accesscheck"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stderr, observe)
	stop()
	os.Exit(code)
}

type runImage func(context.Context, string, bool, []accesscheck.Probe) (string, map[accesscheck.Probe]accesscheck.Observation, error)

func observe(parent context.Context, image string, direct bool, probes []accesscheck.Probe) (string, map[accesscheck.Probe]accesscheck.Observation, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	var imageID string
	var observations map[accesscheck.Probe]accesscheck.Observation
	err := reference.Run(ctx, reference.Options{
		Image: image, NoPull: true, AccessApprovals: true, DirectContainerNetworking: direct, Output: io.Discard,
		MySQLImage: "mysql:8.4.13", PostgreSQLImage: "postgres:17-alpine",
	}, func(ctx context.Context, env *reference.Environment) error {
		imageID = env.RunInfo.GatewayImageID
		// Give B its own second page without changing any other reference scenario.
		for _, source := range []string{"mysql", "postgresql"} {
			if err := env.MutateSyntheticOrders(ctx, source, reference.InsertOrderBeforeFirst, 0); err != nil {
				return err
			}
		}
		var err error
		observations, err = acceptance.ObserveAccess(ctx, env, probes)
		return err
	})
	return imageID, observations, err
}

var imageName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/-]{0,254}$`)
var imageID = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func run(ctx context.Context, args []string, out io.Writer, execute runImage) int {
	flags := flag.NewFlagSet("access-check", flag.ContinueOnError)
	// flag errors can include arbitrary supplied values.
	flags.SetOutput(io.Discard)
	base := flags.String("baseline", "", "trusted cached gateway image")
	next := flags.String("candidate", "", "trusted cached gateway image")
	manifest := flags.String("manifest", "examples/agent-access-check/orders.json", "expected access manifest")
	output := flags.String("report", "access-report.json", "sanitized JSON output path")
	direct := flags.Bool("direct-container-networking", false, "use the disposable Docker bridge")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || !imageName.MatchString(*base) || !imageName.MatchString(*next) || *output == "" {
		fmt.Fprintln(out, "usage: access-check -baseline IMAGE -candidate IMAGE [-manifest FILE] [-report FILE] [-direct-container-networking]")
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	pathInfo, err := os.Stat(*manifest)
	if err != nil || !pathInfo.Mode().IsRegular() || pathInfo.Size() > 64<<10 {
		fmt.Fprintln(out, "expected a readable manifest of at most 64 KiB")
		return 2
	}
	if dest, err := os.Stat(*output); err == nil && (!dest.Mode().IsRegular() || os.SameFile(pathInfo, dest)) {
		fmt.Fprintln(out, "report must be a regular file separate from the manifest")
		return 2
	}
	raw, err := os.ReadFile(*manifest)
	if err != nil {
		fmt.Fprintln(out, "manifest read failed")
		return 2
	}
	plan, err := accesscheck.Parse(raw)
	if err != nil {
		fmt.Fprintln(out, err)
		return 2
	}
	probes := make([]accesscheck.Probe, len(plan))
	for i, c := range plan {
		probes[i] = c.Probe
	}
	fmt.Fprintf(out, "Checking %d requests per image in separate disposable stacks\n", len(probes))
	fmt.Fprintln(out, "[1/2] baseline")
	a, before, errA := execute(ctx, *base, *direct, probes)
	fmt.Fprintln(out, "[2/2] candidate")
	var b string
	var after map[accesscheck.Probe]accesscheck.Observation
	errB := ctx.Err()
	if errB == nil {
		b, after, errB = execute(ctx, *next, *direct, probes)
	}
	report := accesscheck.Compare(plan, before, after)
	report.ManifestSHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	if imageID.MatchString(a) {
		report.BaselineImage = a
	}
	if imageID.MatchString(b) {
		report.CandidateImage = b
	}
	report.BaselineError = errA != nil || report.BaselineImage == ""
	report.CandidateError = errB != nil || report.CandidateImage == ""
	if report.BaselineError || report.CandidateError {
		report.ExitCode = 2
		fmt.Fprintf(out, "Check local images, Docker networking, grant setup and stack cleanup (baseline error=%t, candidate error=%t).\n", report.BaselineError, report.CandidateError)
	} else if a == b {
		fmt.Fprintln(out, "Same image ID: self-check only.")
	}
	if err := saveReport(*output, report); err != nil {
		fmt.Fprintln(out, "report write failed")
		return 2
	}
	printSummary(report, out)
	return report.ExitCode
}

func printSummary(report accesscheck.Report, out io.Writer) {
	passed, changes := 0, 0
	for _, r := range report.Results {
		if r.Baseline == accesscheck.Pass && r.Candidate == accesscheck.Pass {
			passed++
			if r.Change == "same" {
				continue
			}
			changes++
		}
		fmt.Fprintf(out, "%s %s %s %s %s %s: baseline=%s candidate=%s %s", r.Source, r.Protocol, r.Mode, r.Subject, r.Phase, r.Operation, r.Baseline, r.Candidate, r.Change)
		if r.BaselineRowDelta != 0 || r.CandidateRowDelta != 0 {
			fmt.Fprintf(out, " rows vs expected: baseline=%+d candidate=%+d", r.BaselineRowDelta, r.CandidateRowDelta)
		}
		fmt.Fprintln(out)
	}
	fmt.Fprintf(out, "%d/%d paired checks passed, %d approved changes, exit %d\n", passed, len(report.Results), changes, report.ExitCode)
}

// Publish atomically so a partial write cannot become a CI artifact.
func saveReport(path string, report accesscheck.Report) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".access-check-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
