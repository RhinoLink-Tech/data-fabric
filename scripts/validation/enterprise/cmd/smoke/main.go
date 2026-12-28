// Command smoke runs the existing public gateway acceptance against an
// explicitly selected local image. It is not the enterprise row-level matrix.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference"
	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference/acceptance"
)

func main() {
	var options reference.Options
	flag.StringVar(&options.RepoRoot, "repo", "", "repository checkout; defaults to the current directory")
	flag.StringVar(&options.Image, "image", "", "required locally built Data Fabric image")
	flag.StringVar(&options.MySQLImage, "mysql-image", "", "required cached disposable MySQL image")
	flag.StringVar(&options.PostgreSQLImage, "postgres-image", "", "required cached disposable PostgreSQL image")
	flag.BoolVar(&options.DirectContainerNetworking, "direct-container-networking", false, "use reference-container addresses when host loopback is unreachable")
	flag.Parse()
	if strings.TrimSpace(options.Image) == "" || strings.TrimSpace(options.MySQLImage) == "" || strings.TrimSpace(options.PostgreSQLImage) == "" || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "Supply -image, -mysql-image and -postgres-image. Use synthetic fixtures only.")
		os.Exit(2)
	}
	options.NoPull = true
	options.Output = os.Stderr
	options.SessionTTLSeconds = acceptance.SessionTTLSeconds
	options.MaxConcurrentQueriesPerTenant = acceptance.TenantCapacity
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	if err := reference.Run(ctx, options, func(ctx context.Context, env *reference.Environment) error {
		return acceptance.Check(ctx, env, os.Stdout, true)
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
