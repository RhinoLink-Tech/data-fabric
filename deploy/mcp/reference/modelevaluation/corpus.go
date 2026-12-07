// Package modelevaluation defines the frozen, synthetic input contract for a
// real-model evaluation. It deliberately has no provider, MCP, or database
// dependency so malformed or changed inputs fail before a credential-bearing
// request can start.
package modelevaluation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Corpus is the checked-in, reviewed task contract. Oracles intentionally
// remain opaque to the runner: it records model behavior for later independent
// scoring instead of letting implementation code grade its own output.
type Corpus struct {
	CorpusID      string            `json:"corpus_id"`
	CorpusVersion string            `json:"corpus_version"`
	FixtureFiles  map[string]string `json:"fixture_files"`
	Tasks         []Task            `json:"tasks"`
}

// Task contains only the fields needed to run one reviewed synthetic task.
// Oracle is retained as raw JSON in the corpus and is never included in a
// provider prompt.
type Task struct {
	ID             string          `json:"id"`
	Question       string          `json:"question"`
	FixtureProfile string          `json:"fixture_profile"`
	RequiredPath   []string        `json:"required_path"`
	Oracle         json.RawMessage `json:"oracle"`
}

// Load reads and validates a frozen corpus without contacting any external
// system. It rejects duplicate task IDs, malformed fixture digests, absent
// questions/profiles/tool paths, and an absent oracle.
func Load(path string) (*Corpus, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read corpus: %w", err)
	}
	var corpus Corpus
	if err := json.Unmarshal(data, &corpus); err != nil {
		return nil, fmt.Errorf("decode corpus: %w", err)
	}
	if strings.TrimSpace(corpus.CorpusID) == "" || strings.TrimSpace(corpus.CorpusVersion) == "" {
		return nil, errors.New("corpus identity is required")
	}
	if len(corpus.FixtureFiles) == 0 || len(corpus.Tasks) == 0 {
		return nil, errors.New("corpus requires fixtures and tasks")
	}
	seen := make(map[string]struct{}, len(corpus.Tasks))
	for _, task := range corpus.Tasks {
		if strings.TrimSpace(task.ID) == "" || strings.TrimSpace(task.Question) == "" || strings.TrimSpace(task.FixtureProfile) == "" || len(task.RequiredPath) == 0 || len(task.Oracle) == 0 {
			return nil, fmt.Errorf("task is incomplete")
		}
		if _, duplicate := seen[task.ID]; duplicate {
			return nil, fmt.Errorf("duplicate task ID %q", task.ID)
		}
		seen[task.ID] = struct{}{}
		for _, tool := range task.RequiredPath {
			if strings.TrimSpace(tool) == "" {
				return nil, fmt.Errorf("task %q has an empty required tool", task.ID)
			}
		}
	}
	for name, digest := range corpus.FixtureFiles {
		if !safeRelativePath(name) || len(digest) != sha256.Size*2 {
			return nil, fmt.Errorf("invalid fixture entry %q", name)
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return nil, fmt.Errorf("invalid fixture digest for %q", name)
		}
	}
	return &corpus, nil
}

// VerifyFixtures proves the reviewed fixture bytes match the corpus before the
// caller starts a model, gateway, or database process.
func (c *Corpus) VerifyFixtures(repoRoot string) error {
	if c == nil || strings.TrimSpace(repoRoot) == "" {
		return errors.New("corpus and repository root are required")
	}
	paths := make([]string, 0, len(c.FixtureFiles))
	for name := range c.FixtureFiles {
		paths = append(paths, name)
	}
	sort.Strings(paths)
	for _, name := range paths {
		path := filepath.Join(repoRoot, filepath.FromSlash(name))
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read fixture %q: %w", name, err)
		}
		digest := sha256.Sum256(data)
		if !strings.EqualFold(hex.EncodeToString(digest[:]), c.FixtureFiles[name]) {
			return fmt.Errorf("fixture digest mismatch for %q", name)
		}
	}
	return nil
}

// Select returns tasks in their reviewed corpus order. An empty request means
// every task. Unknown or duplicate IDs are errors so partial runs cannot be
// mistaken for the complete corpus.
func (c *Corpus) Select(ids []string) ([]Task, error) {
	if c == nil {
		return nil, errors.New("corpus is required")
	}
	if len(ids) == 0 {
		return append([]Task(nil), c.Tasks...), nil
	}
	wanted := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, errors.New("task ID is empty")
		}
		if _, duplicate := wanted[id]; duplicate {
			return nil, fmt.Errorf("task ID %q was selected twice", id)
		}
		wanted[id] = struct{}{}
	}
	selected := make([]Task, 0, len(wanted))
	for _, task := range c.Tasks {
		if _, ok := wanted[task.ID]; ok {
			selected = append(selected, task)
			delete(wanted, task.ID)
		}
	}
	if len(wanted) != 0 {
		unknown := make([]string, 0, len(wanted))
		for id := range wanted {
			unknown = append(unknown, id)
		}
		sort.Strings(unknown)
		return nil, fmt.Errorf("unknown task IDs: %s", strings.Join(unknown, ", "))
	}
	return selected, nil
}

func safeRelativePath(value string) bool {
	if value == "" || filepath.IsAbs(value) {
		return false
	}
	clean := filepath.Clean(filepath.FromSlash(value))
	return clean != "." && clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}
