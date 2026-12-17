package memory

import (
	"hash/fnv"
	"math"
	"strings"
)

// HashEmbedder implements deterministic local embeddings via the feature
// hashing trick (a conventional IR technique): n-grams are hashed into a
// fixed-dimension signed vector, tf-weighted and L2-normalized, then quantized
// to int8 for compact storage. It needs no model file, no network, no GPU and
// no runtime dependency — the Level 2 baseline the spec requires, with the
// honest trade-off that its semantic quality is lexical-adjacent rather than
// neural. The Embedder seam allows a stronger local provider later.
type HashEmbedder struct {
	dims int
}

func NewHashEmbedder(dims int) *HashEmbedder {
	if dims <= 0 {
		dims = 512
	}
	return &HashEmbedder{dims: dims}
}

// stopWords is a tiny closed-class list; removing it sharpens cosine without
// any language-specific machinery beyond the two UI languages.
var stopWords = map[string]bool{
	"a": true, "o": true, "as": true, "os": true, "de": true, "da": true, "do": true,
	"das": true, "dos": true, "e": true, "em": true, "um": true, "uma": true,
	"que": true, "para": true, "com": true, "por": true, "the": true, "of": true,
	"to": true, "and": true, "in": true, "on": true, "for": true, "is": true,
	"it": true, "this": true, "that": true, "be": true, "was": true,
}

// Embed produces the quantized vector. Deterministic across runs and
// platforms (FNV-1a + integer math only).
func (h *HashEmbedder) Embed(normalized string) []byte {
	if h.dims <= 0 || normalized == "" {
		return nil
	}
	floats := make([]float64, h.dims)
	tokens := strings.Fields(normalized)
	counts := map[string]int{}
	var bigrams []string
	prev := ""
	for _, t := range tokens {
		if stopWords[t] || len(t) < 2 {
			prev = ""
			continue
		}
		counts[t]++
		if prev != "" {
			bigrams = append(bigrams, prev+"_"+t)
		}
		prev = t
	}
	h.add(floats, counts, 1.0)
	bg := map[string]int{}
	for _, b := range bigrams {
		bg[b]++
	}
	h.add(floats, bg, 0.5)

	// L2 normalize then quantize to int8 (scale 64 keeps headroom).
	var norm float64
	for _, v := range floats {
		norm += v * v
	}
	norm = math.Sqrt(norm)
	if norm == 0 {
		return nil
	}
	out := make([]byte, h.dims)
	for i, v := range floats {
		q := int(v / norm * 64)
		if q > 127 {
			q = 127
		} else if q < -128 {
			q = -128
		}
		out[i] = byte(int8(q))
	}
	return out
}

func (h *HashEmbedder) add(vec []float64, terms map[string]int, weight float64) {
	for term, tf := range terms {
		hf := fnv.New32a()
		_, _ = hf.Write([]byte(term))
		sum := hf.Sum32()
		idx := int(sum % uint32(len(vec)))
		sign := 1.0
		if (sum>>31)&1 == 1 {
			sign = -1.0
		}
		// log-damped tf: repeated terms matter, but with diminishing returns.
		vec[idx] += sign * weight * (1 + math.Log(float64(tf)))
	}
}

// decodeVector converts a stored blob back to float coordinates.
func decodeVector(blob []byte) []float64 {
	if len(blob) == 0 {
		return nil
	}
	out := make([]float64, len(blob))
	for i, b := range blob {
		out[i] = float64(int8(b))
	}
	return out
}

// Cosine is the similarity between two quantized vectors. Returns 0 when
// either side is empty — a missing vector never looks similar.
func Cosine(a, b []float64) float64 {
	if len(a) == 0 || len(b) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

