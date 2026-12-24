package views

import (
	"fmt"
	"strings"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// DescribeImportErrors lists the files that failed to load, then the traceback of
// each, as plain text. total counts those that are not in errs too.
func DescribeImportErrors(errs []models.ImportError, total int) string {
	if len(errs) == 0 {
		return "Airflow loaded every DAG file."
	}
	var b strings.Builder
	for _, e := range errs {
		fmt.Fprintf(&b, "%s  %s\n", e.Timestamp.Format("2006-01-02 15:04:05"), e.Filename)
	}
	if more := total - len(errs); more > 0 {
		fmt.Fprintf(&b, "and %d more\n", more)
	}
	for _, e := range errs {
		fmt.Fprintf(&b, "\n%s\n%s\n%s\n", e.Filename, strings.Repeat("-", len(e.Filename)), strings.TrimSpace(e.StackTrace))
	}
	return b.String()
}
