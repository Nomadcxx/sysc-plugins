package aiusage

import (
	"context"
	"errors"
	"strings"
)

type speechifyCollector struct {
	env  Env
	base string
}

// NewSpeechify builds the Speechify TTS API access check.
func NewSpeechify(env Env) Collector {
	return &speechifyCollector{env: env, base: "https://api.speechify.ai"}
}

func (c *speechifyCollector) ID() string { return "speechify" }

func (c *speechifyCollector) Fetch(ctx context.Context) (ProviderReport, error) {
	rep := ProviderReport{ID: c.ID(), Name: "Speechify TTS", UpdatedAt: c.env.now()}
	key := strings.TrimSpace(c.env.key(c.ID()))
	if key == "" {
		key = strings.TrimSpace(c.env.getenv("SPEECHIFY_API_KEY"))
	}
	if key == "" {
		err := &ErrSetup{Tried: []string{"plugin settings", "env SPEECHIFY_API_KEY"}}
		rep.State, rep.Err = StateNeedsSetup, err.Error()
		return rep, err
	}
	var catalog struct {
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	if err := bearerGet(ctx, c.env, c.base+"/v1/audio/models", key, &catalog); err != nil {
		rep.State, rep.Err = StateFault, Scrub(faultMessage(err))
		return rep, errors.New(rep.Err)
	}
	if len(catalog.Models) == 0 || catalog.Models[0].ID == "" {
		rep.State, rep.Err = StateFault, "Speechify returned no available TTS models"
		return rep, errors.New(rep.Err)
	}
	// ponytail: the public API only supports an access check. Add quota
	// windows if Speechify exposes account usage through its API.
	rep.State, rep.Plan = StateNoData, "API connected"
	rep.Err = "Speechify usage is available in the billing dashboard."
	return rep, nil
}
