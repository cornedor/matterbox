package listen

import (
	"cmp"
	"fmt"

	"matterbox/internal/config"
)

// RuleSpecs maps the config's rules to what CompileRules takes, leaving out the
// disabled ones. A rule without a name keeps the number it has in the file, so
// disabling one above it doesn't move its counters.
func RuleSpecs(cfg []config.RuleConfig) []RuleSpec {
	specs := make([]RuleSpec, 0, len(cfg))
	for i, r := range cfg {
		if r.Disabled {
			continue
		}
		actions := make([]ActionSpec, len(r.Actions))
		for j, a := range r.Actions {
			actions[j] = ActionSpec{
				Type:      a.Type,
				Summarize: a.Summarize,
				Urgent:    a.Urgent,
				ChatID:    a.ChatID,
				Command:   a.Command,
				URL:       a.URL,
				Headers:   a.Headers,
				Emoji:     a.Emoji,
				Text:      a.Text,
				Channel:   a.Channel,
				Thread:    a.Thread,
				Key:       a.Key,
				Value:     a.Value,
				By:        a.By,
			}
		}
		spec := RuleSpec{
			Name:    cmp.Or(r.Name, fmt.Sprintf("rule %d", i+1)),
			Stop:    r.Stop,
			On:      []string(r.On),
			Match:   matchSpec(r.Match),
			Actions: actions,
		}
		if r.Schedule != nil {
			spec.Schedule = &ScheduleSpec{Cron: r.Schedule.Cron, Every: r.Schedule.Every}
		}
		specs = append(specs, spec)
	}
	return specs
}

// matchSpec maps a config match (recursing into not:) to the listen form.
func matchSpec(m config.RuleMatchConfig) MatchSpec {
	spec := MatchSpec{
		Channels:     []string(m.Channel),
		Teams:        []string(m.Team),
		Authors:      []string(m.Author),
		Message:      m.Message,
		Mention:      m.Mention,
		DM:           m.DM,
		FromMe:       m.FromMe,
		HasFile:      m.HasFile,
		IsThread:     m.IsThread,
		Viewing:      m.Viewing,
		Following:    m.Following,
		Emoji:        []string(m.Emoji),
		Reactors:     []string(m.Reactor),
		ChannelTypes: []string(m.ChannelType),
		FromBot:      m.FromBot,
	}
	if m.Time != nil {
		spec.Time = &TimeSpec{After: m.Time.After, Before: m.Time.Before, Days: []string(m.Time.Days)}
	}
	if m.Not != nil {
		not := matchSpec(*m.Not)
		spec.Not = &not
	}
	if m.Frequency != nil {
		spec.Frequency = &FrequencySpec{
			Count:  m.Frequency.Count,
			Within: m.Frequency.Within,
			By:     m.Frequency.By,
		}
	}
	if m.Cooldown != nil {
		spec.Cooldown = &CooldownSpec{
			Every: m.Cooldown.Every,
			By:    m.Cooldown.By,
		}
	}
	if len(m.State) > 0 {
		spec.State = make([]StateCondSpec, len(m.State))
		for i, c := range m.State {
			spec.State[i] = StateCondSpec{
				Key:    c.Key,
				Exists: c.Exists,
				Eq:     c.Eq,
				Ne:     c.Ne,
				Gt:     c.Gt,
				Gte:    c.Gte,
				Lt:     c.Lt,
				Lte:    c.Lte,
			}
		}
	}
	return spec
}
