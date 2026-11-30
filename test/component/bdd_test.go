//go:build component

package component

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/cucumber/godog"
)

// TestMain closes the browser the frontend scenarios share once every test
// has run.
func TestMain(m *testing.M) {
	code := m.Run()
	stopChrome()
	os.Exit(code)
}

func TestBDDBackendFeatures(t *testing.T) {
	runBDD(t, "features/backend")
}

func TestBDDFrontendFeatures(t *testing.T) {
	runBDD(t, "features/frontend")
}

func runBDD(t *testing.T, path string) {
	paths, err := shardPaths(path, os.Getenv("BDD_SHARD"))
	if err != nil {
		t.Fatal(err)
	}
	suite := godog.TestSuite{
		Name:                "loop-bdd",
		ScenarioInitializer: initializeScenario,
		Options: &godog.Options{
			Format:      "pretty",
			Paths:       paths,
			Tags:        os.Getenv("GODOG_TAGS"),
			Concurrency: envInt("GODOG_CONCURRENCY", 1),
			TestingT:    t,
		},
	}
	if suite.Run() != 0 {
		t.Fatal("BDD test suite failed")
	}
}

// shardPaths returns the feature files under dir that shard "k/n" (1-based)
// runs, so CI can split a directory across jobs. Files go, most scenarios
// first, to the shard with the fewest scenarios so far, so shards take about
// as long as each other. Every job computes the same split. An empty spec
// runs the whole directory.
func shardPaths(dir, spec string) ([]string, error) {
	if spec == "" {
		return []string{dir}, nil
	}
	var k, n int
	if _, err := fmt.Sscanf(spec, "%d/%d", &k, &n); err != nil || n < 1 || k < 1 || k > n {
		return nil, fmt.Errorf("BDD_SHARD=%q: want k/n with 1 <= k <= n", spec)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.feature"))
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(files))
	for _, f := range files {
		if counts[f], err = countScenarios(f); err != nil {
			return nil, err
		}
	}
	sort.SliceStable(files, func(i, j int) bool {
		if counts[files[i]] != counts[files[j]] {
			return counts[files[i]] > counts[files[j]]
		}
		return files[i] < files[j]
	})
	loads := make([]int, n)
	var mine []string
	for _, f := range files {
		lightest := 0
		for i := range loads {
			if loads[i] < loads[lightest] {
				lightest = i
			}
		}
		loads[lightest] += counts[f]
		if lightest == k-1 {
			mine = append(mine, f)
		}
	}
	if len(mine) == 0 {
		return nil, fmt.Errorf("BDD_SHARD=%s: no feature files in %s for this shard", spec, dir)
	}
	return mine, nil
}

// countScenarios counts a feature file's scenarios, at least one, as the
// weight shardPaths balances.
func countScenarios(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.HasPrefix(strings.TrimSpace(sc.Text()), "Scenario") {
			n++
		}
	}
	return max(n, 1), sc.Err()
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func initializeScenario(ctx *godog.ScenarioContext) {
	tc := NewTestContext()
	var scenario string

	ctx.Before(func(ctx context.Context, sc *godog.Scenario) (context.Context, error) {
		scenario = sc.Name
		resp, err := tc.HTTPClient.Get(tc.BaseURL + "/api/health")
		if err != nil {
			return ctx, fmt.Errorf("server not reachable at %s: %w", tc.BaseURL, err)
		}
		resp.Body.Close()
		return ctx, nil
	})

	ctx.StepContext().After(func(ctx context.Context, st *godog.Step, status godog.StepResultStatus, err error) (context.Context, error) {
		if err != nil && tc.chromeTab != nil {
			tc.chromeTab.reportLost(scenario, st.Text)
		}
		return ctx, nil
	})

	ctx.After(func(ctx context.Context, sc *godog.Scenario, err error) (context.Context, error) {
		tc.cleanup()
		return ctx, nil
	})

	registerBackendSteps(ctx, tc)
	registerAuthSteps(ctx, tc)
	registerFrontendSteps(ctx, tc)
	registerPRSteps(ctx, tc)
}
