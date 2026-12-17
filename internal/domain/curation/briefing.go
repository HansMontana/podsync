package curation

import (
	"fmt"

	"github.com/HansMontana/podsync/internal/domain/catalog"
	"github.com/HansMontana/podsync/internal/domain/playback"
)

type Plan struct {
	ID       string
	Title    string
	Episodes []catalog.Episode
}

// BriefingSectionSelection separates the fixed ordered window from its
// consumption-filtered selection and the broader ordered recovery candidates.
type BriefingSectionSelection struct {
	Window   []catalog.Episode // Ordered episodes within the section limit, before consumption filtering.
	Selected []catalog.Episode // Unconsumed episodes from Window when UnplayedOnly is enabled.
	Eligible []catalog.Episode // Broader ordered recovery candidates, consumption-filtered only when requested.
}

// SelectBriefingSection applies the fixed ordered window before consumption filtering.
func SelectBriefingSection(cfg Config, current catalog.Catalog, section BriefingSection, playbackStates map[string]playback.State) (BriefingSectionSelection, error) {
	ordered, err := FeedOrdered(cfg, current, section.Feed, playbackStates, false, section.Order)
	if err != nil {
		return BriefingSectionSelection{}, err
	}
	window := ordered
	if len(window) > section.Limit {
		window = window[:section.Limit]
	}
	selected := window
	eligible := ordered
	if section.UnplayedOnly {
		selected = unconsumedEpisodes(window, playbackStates)
		eligible = unconsumedEpisodes(ordered, playbackStates)
	}
	return BriefingSectionSelection{
		Window:   append([]catalog.Episode(nil), window...),
		Selected: append([]catalog.Episode(nil), selected...),
		Eligible: append([]catalog.Episode(nil), eligible...),
	}, nil
}

func unconsumedEpisodes(episodes []catalog.Episode, states map[string]playback.State) []catalog.Episode {
	selected := make([]catalog.Episode, 0, len(episodes))
	for _, episode := range episodes {
		if !states[episode.IdentityKey()].Consumed() {
			selected = append(selected, episode)
		}
	}
	return selected
}

func Build(cfg Config, current catalog.Catalog, briefingID string, playbackStates map[string]playback.State) (Plan, error) {
	var briefingConfig *Briefing
	for i := range cfg.Briefings {
		if cfg.Briefings[i].ID == briefingID {
			briefingConfig = &cfg.Briefings[i]
			break
		}
	}
	if briefingConfig == nil {
		return Plan{}, fmt.Errorf("briefing %q not found", briefingID)
	}

	plan := Plan{ID: briefingConfig.ID, Title: briefingConfig.Title}
	for _, section := range briefingConfig.Sections {
		selection, err := SelectBriefingSection(cfg, current, section, playbackStates)
		if err != nil {
			return Plan{}, fmt.Errorf("briefing %q section %q: %w", briefingID, section.Feed, err)
		}
		plan.Episodes = append(plan.Episodes, selection.Selected...)
	}
	return plan, nil
}
