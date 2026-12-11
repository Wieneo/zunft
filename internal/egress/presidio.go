package egress

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Presidio asks a Presidio analyzer for personal data.
type Presidio struct {
	URL    string // e.g. http://presidio:3000
	Client *http.Client
}

// presidioEntities are the kinds of personal data that block a text, all found by patterns.
// Left out: dates, places, nationalities and URLs, which search terms are full of and which
// identify nobody; and PERSON, whose language model takes tools for people ("thanos", "grafana
// loki", "mimir ingester" all score 0.85). Our people's names are on the internal names list,
// and the judge sees every text.
var presidioEntities = []string{
	"EMAIL_ADDRESS", "PHONE_NUMBER", "IP_ADDRESS", "IBAN_CODE", "CREDIT_CARD", "CRYPTO",
	"US_SSN", "US_PASSPORT", "US_DRIVER_LICENSE", "US_BANK_NUMBER", "US_ITIN", "UK_NHS", "MEDICAL_LICENSE",
}

func (p *Presidio) Find(ctx context.Context, text string) ([]Finding, error) {
	body, _ := json.Marshal(map[string]any{
		"text": text, "language": "en", "entities": presidioEntities, "score_threshold": 0.6,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.URL, "/")+"/analyze", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("presidio: %s", res.Status)
	}
	var results []struct {
		Type  string `json:"entity_type"`
		Start int    `json:"start"`
		End   int    `json:"end"`
	}
	if err := json.NewDecoder(res.Body).Decode(&results); err != nil {
		return nil, err
	}
	runes := []rune(text)
	var out []Finding
	for _, r := range results {
		f := Finding{Type: r.Type}
		if r.Start >= 0 && r.End <= len(runes) && r.Start < r.End {
			f.Text = string(runes[r.Start:r.End])
		}
		out = append(out, f)
	}
	return out, nil
}
