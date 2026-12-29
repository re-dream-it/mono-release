package planner

import (
	"fmt"
	"testing"

	"github.com/re-dream-it/mono-release/internal/config"
	"github.com/re-dream-it/mono-release/internal/git"
)

// Each commit touches one service. All services share the same history window.
func BenchmarkBuild(b *testing.B) {
	for _, count := range []int{10, 100} {
		for _, size := range []int{100, 1000} {
			b.Run(fmt.Sprintf("components=%d/commits=%d", count, size), func(b *testing.B) {
				cfg := &config.Config{Components: map[string]config.Component{}}
				r := fake{versions: map[string]string{}}
				for i := range count {
					name := fmt.Sprintf("svc%d", i)
					cfg.Components[name] = config.Component{Paths: []string{"services/" + name + "/**"}}
					r.versions[name] = "1.0.0"
				}
				for i := range size {
					r.commits = append(r.commits, git.Commit{SHA: fmt.Sprintf("%040x", i+1), Subject: "fix: update service", Files: []string{fmt.Sprintf("services/svc%d/main.go", i%count)}})
				}
				b.ReportAllocs()
				for b.Loop() {
					plan, err := Build(cfg, r, Options{})
					if err != nil {
						b.Fatal(err)
					}
					if len(plan.Releases) != count {
						b.Fatal("unexpected release count")
					}
				}
			})
		}
	}
}
