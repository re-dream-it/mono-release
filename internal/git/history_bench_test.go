package git

import (
	"fmt"
	"testing"
)

// Isolate range construction from Git subprocesses and commit parsing.
// Keep the tag count fixed while varying how many distinct commits they point to.
func BenchmarkLoadHistory(b *testing.B) {
	for _, size := range []int{1000, 10000} {
		for _, distinct := range []int{1, 100} {
			b.Run(fmt.Sprintf("commits=%d/bases=%d", size, distinct), func(b *testing.B) {
				g := New("")
				g.grParents = map[string][]string{}
				for i := range size {
					sha := fmt.Sprintf("%040x", size-i)
					g.grOrder = append(g.grOrder, sha)
					g.commits[sha] = Commit{SHA: sha}
					g.grParents[sha] = nil
					if i > 0 {
						g.grParents[g.grOrder[i-1]] = []string{sha}
					}
				}
				tags := make([]string, 100)
				for i := range tags {
					tags[i] = fmt.Sprintf("svc%d@1.0.0", i)
					g.tagCommit[tags[i]] = g.grOrder[100+i%distinct]
				}
				b.ReportAllocs()
				for b.Loop() {
					g.lists = map[string][]string{}
					if err := g.LoadHistory(tags); err != nil {
						b.Fatal(err)
					}
					if len(g.lists[tags[99]]) != 100+99%distinct {
						b.Fatal("unexpected range")
					}
				}
			})
		}
	}
}
