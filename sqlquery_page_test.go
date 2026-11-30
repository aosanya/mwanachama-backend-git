package mwanachamagit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSQLQueryPage_HoldsBothQueriesVerbatim(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("documentation", "3. implementation", "trees-and-commits.md"))
	if err != nil {
		t.Fatalf("read the page: %v", err)
	}
	page := string(raw)
	for name, query := range map[string]string{"folder listing": sqlFolderListing, "recursive listing": sqlRecursiveListing} {
		if !strings.Contains(page, "```sql\n"+query+"\n```") {
			t.Errorf("trees-and-commits.md does not hold the %s query verbatim", name)
		}
	}
}

func TestSQLQueryPage_FilledQueriesReadTheRepositorysTablesInMain(t *testing.T) {
	tables := transportManager(t, newSQLQueryRepo(t).rf).tables
	for name, query := range map[string]string{"folder listing": sqlFolderListing, "recursive listing": sqlRecursiveListing} {
		filled := sqlQueryFor(query, tables)
		if strings.Contains(filled, "{") {
			t.Errorf("%s still has a placeholder after filling: %s", name, filled)
		}
		for _, table := range []string{tables.Branches, tables.Commits, tables.Trees} {
			if !strings.Contains(filled, "main."+table) {
				t.Errorf("%s does not read main.%s", name, table)
			}
		}
	}
}
