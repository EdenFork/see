package app

import (
	"regexp"
	"strconv"
	"strings"

	"see/locales"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type hiddenNameRules struct {
	names, pattern string
	exact          map[string]bool
	regexps        []*regexp.Regexp
	invalidLine    int
}

func (a *App) hiddenRules() *hiddenNameRules {
	if a.cfg == nil {
		return nil
	}
	names, pattern := a.cfg.HiddenNames, a.cfg.HiddenNamePattern
	if rules := a.hidden; rules != nil && rules.names == names && rules.pattern == pattern {
		return rules
	}
	a.hidden = compileHiddenNameRules(names, pattern)
	return a.hidden
}

func compileHiddenNameRules(names, pattern string) *hiddenNameRules {
	rules := &hiddenNameRules{names: names, pattern: pattern, exact: make(map[string]bool)}
	for name := range strings.SplitSeq(names, ",") {
		if name = strings.TrimSpace(name); name != "" {
			rules.exact[name] = true
		}
	}
	for index, line := range strings.Split(strings.ReplaceAll(pattern, "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		compiled, err := regexp.Compile(line)
		if err != nil {
			rules.invalidLine = index + 1
			rules.regexps = nil
			break
		}
		rules.regexps = append(rules.regexps, compiled)
	}
	return rules
}

func (rules *hiddenNameRules) matches(slashRel string) bool {
	if slashRel == "." || (len(rules.exact) == 0 && len(rules.regexps) == 0) {
		return false
	}
	for name := range strings.SplitSeq(slashRel, "/") {
		if rules.exact[name] {
			return true
		}
		for _, pattern := range rules.regexps {
			if pattern.MatchString(name) {
				return true
			}
		}
	}
	return false
}

func (a *App) hiddenNamePatternRow() {
	label := locales.HiddenNamePattern()
	rules := a.hiddenRules()
	if draft := a.settings.invalidNameRules; draft != nil {
		rules = draft
	}
	pattern := ui.NewSignal(rules.pattern)
	errMsg := ui.NewSignal("")
	if rules.invalidLine != 0 {
		errMsg.Set(locales.HiddenNamePatternError(strconv.Itoa(rules.invalidLine)))
	}
	detail := func() string {
		if msg := errMsg.Get(); msg != "" {
			return msg
		}
		return locales.HiddenNamePatternHelp()
	}
	ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(2)).Children(func() {
		ui.Text(label)
		ui.Text(detail).Style(style.FontSize(12), style.TextColor(mutedColor))
	})
	ui.TextArea(pattern).Placeholder("\\.csproj$\n\\.sln$").
		OnChange(func() {
			edited := compileHiddenNameRules(a.cfg.HiddenNames, pattern.Get())
			if edited.invalidLine != 0 {
				a.settings.invalidNameRules = edited
				errMsg.Set(locales.HiddenNamePatternError(strconv.Itoa(edited.invalidLine)))
				return
			}
			a.settings.invalidNameRules = nil
			errMsg.Set("")
			a.hidden = edited
			a.cfg.HiddenNamePattern = pattern.Get()
			a.filter.forQuery = ""
			a.filter.refreshView()
			a.settingsChanged()
		}).
		Label(label).
		Style(style.Width(style.Percent(48)), style.MaxWidth(260), style.Height(68)).
		Error(errMsg)
}
