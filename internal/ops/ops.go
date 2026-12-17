// Package ops exposes the catalog-enrichment operator pipeline as
// subcommands of the lena binary. Production images are distroless and
// shell-less; embedding the operator tools here lets an operator run
// import/activate/map/link against a production database using the exact
// immutable image the deployment verified, with no compilation or extra
// tooling on the host:
//
//	docker run --rm --network lena2_default -v /archives:/archives:ro \
//	  ghcr.io/jradams472/lena2-api@sha256:... \
//	  /app/lena ops import -archive /archives/branded.zip -type branded
//
// The logic is identical to the development binaries under tools/, which
// delegate here so the two never drift.
package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
)

func connect(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	return pgxpool.New(ctx, dsn)
}

// Dispatch routes `lena ops <subcommand>` to the operator pipeline steps.
func Dispatch(sub string, args []string) int {
	switch sub {
	case "import":
		return Import(args)
	case "activate":
		return Activate(args)
	case "map":
		return Map(args)
	case "mint":
		return Mint(args)
	case "link":
		return Link(args)
	default:
		fmt.Fprintf(os.Stderr, "error: unknown ops subcommand %q — want import|activate|map|mint|link\n", sub)
		return 2
	}
}

func emitJSON(reportOut string, report any) int {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: marshal report: %v\n", err)
		return 1
	}
	if reportOut == "" {
		fmt.Println(string(data))
		return 0
	}
	if err := os.WriteFile(reportOut, data, 0o600); err != nil { //nolint:gosec // operator-supplied output path is the tool's input
		fmt.Fprintf(os.Stderr, "error: write report: %v\n", err)
		return 1
	}
	fmt.Printf("report written to %s\n", reportOut)
	return 0
}
