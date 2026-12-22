package mail

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"io"
	"math"
	"strings"
	"sync"
)

// langidModel is the model of langid.py 1.1.6 (97 languages): the numbers of states,
// features and languages (uint32), the languages (4 bytes each), their log priors, the
// log probabilities of the features (float32), the transitions of the automaton
// (uint16) and the features produced by each state (a count then uint16).
//
//go:embed langid.bin.gz
var langidModel []byte

// languages is a naive Bayes classifier over byte n-grams.
type languages struct {
	names    []string
	priors   []float64
	weights  []float32
	next     []uint16
	produced [][]uint16
}

var loadLanguages = sync.OnceValues(func() (*languages, error) {
	z, err := gzip.NewReader(bytes.NewReader(langidModel))
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(z, 64<<20))
	if err != nil {
		return nil, err
	}
	u16 := func() uint16 { v := binary.LittleEndian.Uint16(b); b = b[2:]; return v }
	u32 := func() uint32 { v := binary.LittleEndian.Uint32(b); b = b[4:]; return v }
	states, features, classes := int(u32()), int(u32()), int(u32())
	l := &languages{weights: make([]float32, features*classes), next: make([]uint16, states*256), produced: make([][]uint16, states)}
	for range classes {
		l.names = append(l.names, strings.TrimRight(string(b[:4]), "\x00"))
		b = b[4:]
	}
	for range classes {
		l.priors = append(l.priors, float64(math.Float32frombits(u32())))
	}
	for i := range l.weights {
		l.weights[i] = math.Float32frombits(u32())
	}
	for i := range l.next {
		l.next[i] = u16()
	}
	for i := range l.produced {
		if n := int(u16()); n > 0 {
			l.produced[i] = make([]uint16, n)
			for j := range n {
				l.produced[i][j] = u16()
			}
		}
	}
	return l, nil
})

// detectLanguage is the most likely language of the text and its probability.
func detectLanguage(text string) (string, float64, error) {
	l, err := loadLanguages()
	if err != nil {
		return "", 0, err
	}
	visits := map[uint16]int{}
	state := uint16(0)
	for i := range len(text) {
		state = l.next[int(state)<<8|int(text[i])]
		visits[state]++
	}
	counts := map[uint16]int{}
	for s, n := range visits {
		for _, f := range l.produced[s] {
			counts[f] += n
		}
	}
	scores := append([]float64{}, l.priors...)
	for f, n := range counts {
		row := l.weights[int(f)*len(scores):]
		for c := range scores {
			scores[c] += float64(n) * float64(row[c])
		}
	}
	best := 0
	for c := range scores {
		if scores[c] > scores[best] {
			best = c
		}
	}
	// the scores are logarithms, far too low for an exponential: only their
	// differences are
	total := 0.0
	for _, s := range scores {
		total += math.Exp(s - scores[best])
	}
	return l.names[best], 1 / total, nil
}
