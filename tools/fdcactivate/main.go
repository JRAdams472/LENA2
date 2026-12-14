// Command fdcactivate is the development binary for the catalog-enrichment
// operator pipeline. The implementation lives in internal/ops and is
// identical to the production `lena ops` subcommand, so operators run the
// exact same code path in rehearsal and production.
package main

import (
	"os"

	"github.com/JRAdams472/LENA2/internal/ops"
)

func main() {
	os.Exit(ops.Activate(os.Args[1:]))
}
