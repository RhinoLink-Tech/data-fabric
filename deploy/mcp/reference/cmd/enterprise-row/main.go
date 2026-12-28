// Command enterprise-row runs the E05 row-security acceptance fixture using
// only cached images in an isolated, disposable reference Compose project.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference"
	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference/acceptance"
)

func main() {
	options := reference.Options{
		NoPull:          true,
		Output:          os.Stderr,
		MySQLImage:      "mysql:8.4.13",
		PostgreSQLImage: "postgres:17-alpine",
	}
	flag.BoolVar(&options.MultiReplica, "replicas", false, "verify approvals across two REST and two remote MCP owners")
	flag.BoolVar(&options.AccessApprovals, "check-approvals", false, "run temporary gateway approval checks instead of the native row fixture")
	flag.StringVar(&options.Image, "image", "", "required locally cached Data Fabric gateway image")
	flag.BoolVar(&options.DirectContainerNetworking, "direct-container-networking", false, "connect via the disposable Docker bridge instead of published ports")
	flag.Parse()
	if options.Image == "" || flag.NArg() != 0 || options.MultiReplica && !options.AccessApprovals {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	err := reference.Run(ctx, options, func(ctx context.Context, env *reference.Environment) error {
		if options.AccessApprovals {
			return acceptance.CheckTemporaryAccess(ctx, env, os.Stdout)
		}
		return acceptance.CheckEnterpriseRows(ctx, env, os.Stdout)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
