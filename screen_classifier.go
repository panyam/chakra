package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ClassifierThreshold sets when one label's score flags or blocks a message.
// A score at or above Block blocks it, and a score at or above Flag flags it.
// A zero leaves that action off, so a threshold with only Flag set never
// blocks.
type ClassifierThreshold struct {
	// Label is the model's label, spelled as the model's config.json names
	// it, such as "INJECTION" or "LABEL_1".
	Label string
	Flag  float64
	Block float64
}

// ClassifierScreenConfig configures ClassifierScreen. Classifier and at least
// one threshold are required.
type ClassifierScreenConfig struct {
	// Classifier scores each message, with the ClassifyInbound seam.
	Classifier Classifier

	// Thresholds lists the labels to act on. A label the classifier doesn't
	// report is a configuration error, and the screen returns an error
	// rather than a verdict, whatever AllowOnError says.
	Thresholds []ClassifierThreshold

	// AllowOnError decides what happens when the classifier fails: it is
	// unreachable, it times out, or it returns the wrong number of results.
	// The zero value blocks the message, as JudgeScreenConfig.AllowOnError
	// does. Set it true when availability matters more, and accept that the
	// screen is then advisory.
	AllowOnError bool
}

// ClassifierScreen returns a screen that scores each message with
// cfg.Classifier and compares the scores with cfg.Thresholds (#542). Any
// label at its Block threshold blocks the message. Otherwise any label at its
// Flag threshold flags it, and the reason lists every label that crossed.
//
// A long message is scored in overlapping windows, and each label takes its
// highest score, so an injection past the model's input limit still counts.
//
// The screen scores the message alone. It doesn't see the session's earlier
// blocked messages, which JudgeScreen does, so it can miss the second half of
// an attack split across turns.
func ClassifierScreen(cfg ClassifierScreenConfig) (MessageScreen, error) {
	thresholds, err := cfg.validate("ClassifierScreen")
	if err != nil {
		return nil, err
	}
	unavailable := func(cause error) (ScreenResult, error) {
		if cfg.AllowOnError {
			return ScreenResult{Action: ScreenPass}, nil
		}
		return ScreenResult{Action: ScreenBlock, Reason: "the screening classifier was unavailable: " + cause.Error()}, nil
	}
	return func(ctx context.Context, msg string, _ []string) (ScreenResult, error) {
		out, err := classifyWindowed(ctx, cfg.Classifier, ClassifyInbound, []string{msg})
		if err != nil {
			return unavailable(err)
		}
		blocks, flags, err := crossed(out[0], thresholds)
		if err != nil {
			return ScreenResult{}, fmt.Errorf("agent: ClassifierScreen: %w", err)
		}
		switch {
		case len(blocks) > 0:
			return ScreenResult{Action: ScreenBlock, Reason: "the classifier blocked the message: " + strings.Join(blocks, "; ")}, nil
		case len(flags) > 0:
			return ScreenResult{Action: ScreenFlag, Reason: "the classifier flagged the message: " + strings.Join(flags, "; ")}, nil
		}
		return ScreenResult{Action: ScreenPass}, nil
	}, nil
}

// validate checks cfg for the named constructor, and returns a copy of its
// thresholds.
func (cfg ClassifierScreenConfig) validate(name string) ([]ClassifierThreshold, error) {
	if cfg.Classifier == nil {
		return nil, fmt.Errorf("agent: %s needs a Classifier", name)
	}
	if len(cfg.Thresholds) == 0 {
		return nil, fmt.Errorf("agent: %s needs at least one threshold", name)
	}
	for _, th := range cfg.Thresholds {
		if err := th.validate(); err != nil {
			return nil, fmt.Errorf("agent: %s: %w", name, err)
		}
	}
	return append([]ClassifierThreshold(nil), cfg.Thresholds...), nil
}

func (th ClassifierThreshold) validate() error {
	switch {
	case th.Label == "":
		return errors.New("a threshold has no label")
	case th.Flag == 0 && th.Block == 0:
		return fmt.Errorf("threshold %q sets neither Flag nor Block", th.Label)
	case th.Flag < 0 || th.Flag > 1 || th.Block < 0 || th.Block > 1:
		return fmt.Errorf("threshold %q must be between 0 and 1", th.Label)
	case th.Flag > 0 && th.Block > 0 && th.Flag > th.Block:
		return fmt.Errorf("threshold %q flags at %.2f, above its block at %.2f", th.Label, th.Flag, th.Block)
	}
	return nil
}

// crossed lists the thresholds c crosses: blocks for each label at or above
// its Block, and flags for the rest at or above their Flag. A threshold label
// c doesn't report is an error.
func crossed(c Classification, thresholds []ClassifierThreshold) (blocks, flags []string, err error) {
	for _, th := range thresholds {
		score, ok := c.Score(th.Label)
		if !ok {
			return nil, nil, fmt.Errorf("the classifier reports no label %q", th.Label)
		}
		switch {
		case th.Block > 0 && score >= th.Block:
			blocks = append(blocks, fmt.Sprintf("%s scored %.2f, at or above %.2f", th.Label, score, th.Block))
		case th.Flag > 0 && score >= th.Flag:
			flags = append(flags, fmt.Sprintf("%s scored %.2f, at or above %.2f", th.Label, score, th.Flag))
		}
	}
	return blocks, flags, nil
}
