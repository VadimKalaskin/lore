// Package embedtest provides a deterministic in-process embedder for tests.
package embedtest

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"regexp"
	"strings"
	"sync"

	"github.com/VadimKalaskin/lore/internal/embed"
)

var wordRe = regexp.MustCompile(`[\p{L}\p{N}]+`)

// Fake hashes lower-cased words into a bag-of-words vector, so identical
// texts have cosine 1 and texts sharing words are close. It can be switched
// off to simulate Ollama being down.
type Fake struct {
	mu     sync.Mutex
	down   bool
	reject map[string]bool
	limit  int
	calls  int
}

// SetMaxRunes makes inputs longer than n runes fail with embed.ErrRejected,
// like a model whose context is exceeded; 0 disables the limit.
func (f *Fake) SetMaxRunes(n int) {
	f.mu.Lock()
	f.limit = n
	f.mu.Unlock()
}

// New returns a working fake embedder.
func New() *Fake { return &Fake{reject: map[string]bool{}} }

// SetDown makes Embed fail with embed.ErrUnavailable while down is true.
func (f *Fake) SetDown(down bool) {
	f.mu.Lock()
	f.down = down
	f.mu.Unlock()
}

// Reject makes any input containing substr fail with embed.ErrRejected.
func (f *Fake) Reject(substr string) {
	f.mu.Lock()
	f.reject[substr] = true
	f.mu.Unlock()
}

// Calls returns the number of Embed calls so far.
func (f *Fake) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// Embed implements embed.Embedder.
func (f *Fake) Embed(_ context.Context, texts []string) ([][]float32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.down {
		return nil, fmt.Errorf("%w: fake is down", embed.ErrUnavailable)
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		if n := len([]rune(t)); f.limit > 0 && n > f.limit {
			return nil, fmt.Errorf("%w: fake context exceeded (%d > %d runes)", embed.ErrRejected, n, f.limit)
		}
		for s := range f.reject {
			if strings.Contains(t, s) {
				return nil, fmt.Errorf("%w: fake rejects %q", embed.ErrRejected, s)
			}
		}
		out[i] = Vector(t)
	}
	return out, nil
}

// Vector is the fake embedding of text.
func Vector(text string) []float32 {
	v := make([]float32, embed.Dim)
	for _, w := range wordRe.FindAllString(strings.ToLower(text), -1) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(w))
		v[h.Sum32()%embed.Dim]++
	}
	var sum float64
	for _, x := range v {
		sum += float64(x * x)
	}
	if sum == 0 {
		v[0] = 1
		return v
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
	return v
}
