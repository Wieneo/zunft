package egress

import (
	"bufio"
	"compress/gzip"
	"embed"
	"strings"
	"sync"
	"unicode"
)

// The 50,000 most frequent English and German words (words/NOTICE.md), to tell internal names
// made of ordinary words from distinctive ones (D79).
//
//go:embed words/*.txt.gz
var wordFiles embed.FS

var dictionary = sync.OnceValue(func() map[string]bool {
	words := make(map[string]bool, 100000)
	for _, name := range []string{"words/en.txt.gz", "words/de.txt.gz"} {
		f, err := wordFiles.Open(name)
		if err != nil {
			panic("egress: " + err.Error()) // embedded: can't happen
		}
		z, err := gzip.NewReader(f)
		if err != nil {
			panic("egress: " + err.Error())
		}
		s := bufio.NewScanner(z)
		for s.Scan() {
			if w := normalize(s.Text()); w != "" {
				words[w] = true
			}
		}
		_ = f.Close()
	}
	return words
})

// ordinaryWords: every word of the name is a common English or German word, without digits:
// Ledger, cluster-management, hello-world-service. k8s-agents, gitops-demo and opsdeck aren't.
func ordinaryWords(name string) bool {
	words := strings.Fields(normalize(name))
	if len(words) == 0 {
		return false
	}
	dict := dictionary()
	for _, w := range words {
		if !dict[w] || strings.ContainsFunc(w, unicode.IsDigit) {
			return false
		}
	}
	return true
}
