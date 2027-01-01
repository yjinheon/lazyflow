package views

import "strings"

// tsv renders a table as tab-separated text, as spreadsheets take it, or nothing if it
// has no rows. Only a value that would break the table is quoted, so that JSON stays
// readable.
func tsv(headers []string, rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	for _, row := range append([][]string{headers}, rows...) {
		for i, value := range row {
			if i > 0 {
				b.WriteByte('\t')
			}
			if strings.ContainsAny(value, "\t\r\n") || strings.HasPrefix(value, `"`) {
				value = `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
			}
			b.WriteString(value)
		}
		b.WriteByte('\n')
	}
	return b.String()
}
