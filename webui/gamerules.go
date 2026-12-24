package main

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type GameRule struct {
	Name  string
	Value string
	Kind  string // bool, int or text
}

var (
	ruleNameRe  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	ruleValueRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

// ParseGameRules parses the response of the "gamerule" command, which BDS prints on one line:
// "commandBlockOutput = true, doDayLightCycle = true, ..., randomTickSpeed = 1, playerWaypoints = everyone"
func ParseGameRules(lines []Line) []GameRule {
	for _, l := range lines {
		if !strings.Contains(l.Msg, " = ") {
			continue
		}
		var rules []GameRule
		for _, part := range strings.Split(l.Msg, ", ") {
			name, value, ok := strings.Cut(part, " = ")
			name, value = strings.TrimSpace(name), strings.TrimSpace(value)
			if !ok || !ruleNameRe.MatchString(name) {
				rules = nil
				break
			}
			rules = append(rules, GameRule{Name: name, Value: value, Kind: ruleKind(value)})
		}
		if len(rules) > 0 {
			sort.Slice(rules, func(i, j int) bool {
				if rules[i].Kind != rules[j].Kind {
					return rules[i].Kind < rules[j].Kind
				}
				return strings.ToLower(rules[i].Name) < strings.ToLower(rules[j].Name)
			})
			return rules
		}
	}
	return nil
}

func ruleKind(v string) string {
	if v == "true" || v == "false" {
		return "bool"
	}
	if _, err := strconv.Atoi(v); err == nil {
		return "int"
	}
	return "text"
}
