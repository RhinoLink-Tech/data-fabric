package modelevaluation

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSelectAndVerifyFixtures(t *testing.T) {
	root := t.TempDir()
	fixture := filepath.Join(root, "fixtures", "sample.txt")
	if err := os.MkdirAll(filepath.Dir(fixture), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixture, []byte("synthetic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	corpusPath := filepath.Join(root, "corpus.json")
	const corpus = `{"corpus_id":"test","corpus_version":"1","fixture_files":{"fixtures/sample.txt":"18c4f85a180cf29ddc1f8e3a3143ff54d643d1c306dbe610f4f70482632071d4"},"tasks":[{"id":"M01","question":"question","fixture_profile":"profile","required_path":["list_data_sources"],"oracle":{"terminal":"correct"}}]}`
	if err := os.WriteFile(corpusPath, []byte(corpus), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(corpusPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := loaded.VerifyFixtures(root); err != nil {
		t.Fatal(err)
	}
	selected, err := loaded.Select([]string{"M01"})
	if err != nil || len(selected) != 1 || selected[0].ID != "M01" {
		t.Fatalf("select = %#v, %v", selected, err)
	}
	if _, err := loaded.Select([]string{"missing"}); err == nil {
		t.Fatal("unknown task was accepted")
	}
}
