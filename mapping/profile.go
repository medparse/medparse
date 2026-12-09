package mapping

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	medparse "github.com/medparse/medparse"
)

const maxRuleRegexBytes = 1024

// NullPolicy controls how HL7 explicit null ("") values are handled by a mapping rule.
type NullPolicy string

const (
	// NullPreserve preserves explicit HL7 null "" as StateExplicitNull (Text="",
	// IsExplicitNull()=true) and stops fallback evaluation. Zero-value default.
	NullPreserve NullPolicy = "preserve"

	// NullTreatAsEmpty treats explicit HL7 null "" as empty so subsequent fallback paths
	// or Default values may apply.
	NullTreatAsEmpty NullPolicy = "treat_as_empty"

	// NullReject returns ErrCodeExplicitNull when the target field carries HL7 "".
	NullReject NullPolicy = "reject"
)

// FieldRule declaratively maps a logical field using ordered fallback Terser paths,
// optional bounded RE2 regex extraction, explicit null handling, and defaults.
type FieldRule struct {
	Paths      []string   `json:"paths"`
	Regex      string     `json:"regex,omitempty"`
	NullPolicy NullPolicy `json:"null_policy,omitempty"`
	Default    string     `json:"default,omitempty"`
	Required   bool       `json:"required,omitempty"`
	TrimSpace  bool       `json:"trim_space,omitempty"`
}

// ProfileConfig defines a JSON-serializable, per-tenant / per-connection HL7 parse
// and extraction configuration.
type ProfileConfig struct {
	ID      string                `json:"id,omitempty"`
	Extends string                `json:"extends,omitempty"`
	Parse   medparse.ParseOptions `json:"parse,omitempty"`
	Fields  map[string]FieldRule  `json:"fields,omitempty"`
}

// ExtractedValue holds the extracted text, its wire FieldState, and the path that matched.
type ExtractedValue struct {
	Text        string              `json:"text"`
	State       medparse.FieldState `json:"state"`
	MatchedPath string              `json:"matched_path,omitempty"`
}

// IsExplicitNull reports whether extraction observed HL7 explicit null "".
func (v ExtractedValue) IsExplicitNull() bool {
	return v.State == medparse.StateExplicitNull
}

// IsPresent reports whether a non-empty value was extracted.
func (v ExtractedValue) IsPresent() bool {
	return v.State == medparse.StatePresent
}

type compiledRule struct {
	paths      []*medparse.CompiledPath
	regex      *regexp.Regexp
	regexRaw   string
	nullPolicy NullPolicy
	defVal     string
	required   bool
	trimSpace  bool
}

// Profile is an immutable, pre-compiled parser + extraction configuration safe for
// concurrent multi-tenant execution.
type Profile struct {
	id     string
	hash   string
	parser *medparse.Parser
	rules  map[string]compiledRule
	keys   []string
}

// Compile resolves inheritance via Extends, validates all paths, regexes, and ParseOptions,
// builds an immutable Parser and deterministic Hash, and returns the compiled Profile.
func Compile(cfg ProfileConfig, presetMaps ...map[string]ProfileConfig) (*Profile, error) {
	resolved, err := resolveInheritance(cfg, presetMaps...)
	if err != nil {
		return nil, err
	}

	parser, err := medparse.NewParser(resolved.Parse)
	if err != nil {
		return nil, err
	}

	rules := make(map[string]compiledRule, len(resolved.Fields))
	keys := make([]string, 0, len(resolved.Fields))
	for k := range resolved.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		r := resolved.Fields[key]
		cr, err := compileFieldRule(key, r)
		if err != nil {
			return nil, err
		}
		rules[key] = cr
	}

	hash, err := computeProfileHash(resolved.ID, resolved.Parse, keys, resolved.Fields)
	if err != nil {
		return nil, err
	}

	return &Profile{
		id:     resolved.ID,
		hash:   hash,
		parser: parser,
		rules:  rules,
		keys:   keys,
	}, nil
}

// ParseProfileConfigJSON parses a JSON-encoded ProfileConfig.
func ParseProfileConfigJSON(data []byte) (ProfileConfig, error) {
	var cfg ProfileConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ProfileConfig{}, &medparse.ParseError{
			Code:         medparse.ErrCodeConfig,
			Msg:          fmt.Sprintf("parsing profile JSON: %v", err),
			SegmentIndex: -1,
		}
	}
	return cfg, nil
}

// LoadProfileConfig reads and unmarshals a ProfileConfig from disk.
func LoadProfileConfig(path string) (ProfileConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ProfileConfig{}, fmt.Errorf("mapping: reading profile file: %w", err)
	}
	return ParseProfileConfigJSON(data)
}

// ID returns the configured profile identifier.
func (p *Profile) ID() string {
	return p.id
}

// Hash returns the deterministic SHA-256 hex digest of the resolved profile configuration.
func (p *Profile) Hash() string {
	return p.hash
}

// Parser returns the immutable Parser bound to this Profile.
func (p *Profile) Parser() *medparse.Parser {
	return p.parser
}

// Framer returns the immutable shared Framer bound to this Profile's Parser.
func (p *Profile) Framer() *medparse.Framer {
	return p.parser.Framer()
}

// ParseBytes frames and parses raw wire bytes using this Profile's ParseOptions.
func (p *Profile) ParseBytes(raw []byte) (*medparse.Message, error) {
	return p.parser.ParseBytes(raw)
}

// ParseString frames and parses raw wire text using this Profile's ParseOptions.
func (p *Profile) ParseString(raw string) (*medparse.Message, error) {
	return p.parser.ParseString(raw)
}

// Extract evaluates the named rule against msg.
func (p *Profile) Extract(msg *medparse.Message, key string) (ExtractedValue, error) {
	if msg == nil {
		return ExtractedValue{State: medparse.StateAbsent}, nil
	}
	segs := make([]*medparse.Segment, len(msg.Segments))
	for i := range msg.Segments {
		segs[i] = &msg.Segments[i]
	}
	return p.extractFromSegs(segs, key)
}

// ExtractAll evaluates all configured rules against msg.
func (p *Profile) ExtractAll(msg *medparse.Message) (map[string]ExtractedValue, error) {
	if msg == nil {
		return make(map[string]ExtractedValue), nil
	}
	segs := make([]*medparse.Segment, len(msg.Segments))
	for i := range msg.Segments {
		segs[i] = &msg.Segments[i]
	}
	return p.extractAllFromSegs(segs)
}

// ExtractFromGroup evaluates the named rule scoped strictly to group.
func (p *Profile) ExtractFromGroup(group *medparse.SegmentGroup, key string) (ExtractedValue, error) {
	if group == nil {
		return ExtractedValue{State: medparse.StateAbsent}, nil
	}
	return p.extractFromSegs(group.Segments, key)
}

// ExtractAllFromGroup evaluates all configured rules scoped strictly to group.
func (p *Profile) ExtractAllFromGroup(group *medparse.SegmentGroup) (map[string]ExtractedValue, error) {
	if group == nil {
		return make(map[string]ExtractedValue), nil
	}
	return p.extractAllFromSegs(group.Segments)
}

func (p *Profile) extractAllFromSegs(segs []*medparse.Segment) (map[string]ExtractedValue, error) {
	out := make(map[string]ExtractedValue, len(p.keys))
	for _, key := range p.keys {
		v, err := p.extractFromSegs(segs, key)
		if err != nil {
			return nil, err
		}
		out[key] = v
	}
	return out, nil
}

func (p *Profile) extractFromSegs(segs []*medparse.Segment, key string) (ExtractedValue, error) {
	rule, ok := p.rules[key]
	if !ok {
		return ExtractedValue{}, &medparse.ParseError{
			Code:         medparse.ErrCodeConfig,
			Msg:          fmt.Sprintf("unknown mapping field %q", key),
			SegmentIndex: -1,
		}
	}

	sawExplicitNull := false
	matchedNullPath := ""

	for _, cp := range rule.paths {
		val, err := cp.EvalSegments(segs)
		if err != nil {
			return ExtractedValue{}, err
		}
		switch val.State {
		case medparse.StateAbsent, medparse.StateEmpty:
			continue
		case medparse.StateExplicitNull:
			switch rule.nullPolicy {
			case NullReject:
				return ExtractedValue{}, &medparse.ParseError{
					Code:         medparse.ErrCodeExplicitNull,
					Msg:          fmt.Sprintf("explicit null rejected for field %q", key),
					SegmentIndex: -1,
				}
			case NullTreatAsEmpty:
				sawExplicitNull = true
				matchedNullPath = cp.String()
				continue
			default: // NullPreserve
				return ExtractedValue{
					Text:        "",
					State:       medparse.StateExplicitNull,
					MatchedPath: cp.String(),
				}, nil
			}
		case medparse.StatePresent:
			text := val.Text
			if rule.trimSpace {
				text = strings.TrimSpace(text)
			}
			if rule.regex != nil {
				m := rule.regex.FindStringSubmatch(text)
				if len(m) == 0 {
					continue
				}
				if len(m) > 1 {
					text = m[1]
				} else {
					text = m[0]
				}
			}
			if text == "" {
				continue
			}
			return ExtractedValue{
				Text:        text,
				State:       medparse.StatePresent,
				MatchedPath: cp.String(),
			}, nil
		}
	}

	if rule.defVal != "" {
		return ExtractedValue{
			Text:  rule.defVal,
			State: medparse.StatePresent,
		}, nil
	}

	if rule.required {
		return ExtractedValue{}, &medparse.ValidationError{
			MessageType: p.id,
			Missing:     []string{key},
		}
	}

	if sawExplicitNull && rule.nullPolicy == NullTreatAsEmpty {
		return ExtractedValue{
			Text:        "",
			State:       medparse.StateEmpty,
			MatchedPath: matchedNullPath,
		}, nil
	}

	return ExtractedValue{State: medparse.StateAbsent}, nil
}

func compileFieldRule(key string, rule FieldRule) (compiledRule, error) {
	if len(rule.Paths) == 0 && rule.Default == "" {
		return compiledRule{}, &medparse.ParseError{
			Code:         medparse.ErrCodeConfig,
			Msg:          fmt.Sprintf("field rule %q has no paths or default", key),
			SegmentIndex: -1,
		}
	}

	policy := rule.NullPolicy
	if policy == "" {
		policy = NullPreserve
	}
	switch policy {
	case NullPreserve, NullTreatAsEmpty, NullReject:
	default:
		return compiledRule{}, &medparse.ParseError{
			Code:         medparse.ErrCodeConfig,
			Msg:          fmt.Sprintf("invalid null_policy %q on field %q", policy, key),
			SegmentIndex: -1,
		}
	}

	compiledPaths := make([]*medparse.CompiledPath, len(rule.Paths))
	for i, p := range rule.Paths {
		cp, err := medparse.CompilePath(p)
		if err != nil {
			return compiledRule{}, err
		}
		compiledPaths[i] = cp
	}

	var re *regexp.Regexp
	if rule.Regex != "" {
		if len(rule.Regex) > maxRuleRegexBytes {
			return compiledRule{}, &medparse.ParseError{
				Code:         medparse.ErrCodeConfig,
				Msg:          fmt.Sprintf("regex for field %q exceeds %d bytes", key, maxRuleRegexBytes),
				SegmentIndex: -1,
			}
		}
		compiled, err := regexp.Compile(rule.Regex)
		if err != nil {
			return compiledRule{}, &medparse.ParseError{
				Code:         medparse.ErrCodeConfig,
				Msg:          fmt.Sprintf("invalid regex on field %q: %v", key, err),
				SegmentIndex: -1,
			}
		}
		re = compiled
	}

	return compiledRule{
		paths:      compiledPaths,
		regex:      re,
		regexRaw:   rule.Regex,
		nullPolicy: policy,
		defVal:     rule.Default,
		required:   rule.Required,
		trimSpace:  rule.TrimSpace,
	}, nil
}

func resolveInheritance(cfg ProfileConfig, presetMaps ...map[string]ProfileConfig) (ProfileConfig, error) {
	registry := DefaultPresets()
	for _, m := range presetMaps {
		for k, v := range m {
			registry[k] = v
		}
	}

	var chain []ProfileConfig
	chain = append(chain, cfg)
	visited := make(map[string]bool)
	if cfg.ID != "" {
		visited[cfg.ID] = true
	}

	curExtends := cfg.Extends
	for curExtends != "" {
		if len(chain) >= 16 || visited[curExtends] {
			return ProfileConfig{}, &medparse.ParseError{
				Code:         medparse.ErrCodeConfig,
				Msg:          fmt.Sprintf("cyclic profile extends reference %q", curExtends),
				SegmentIndex: -1,
			}
		}
		visited[curExtends] = true
		parent, ok := registry[curExtends]
		if !ok {
			return ProfileConfig{}, &medparse.ParseError{
				Code:         medparse.ErrCodeConfig,
				Msg:          fmt.Sprintf("unknown parent preset %q", curExtends),
				SegmentIndex: -1,
			}
		}
		chain = append(chain, parent)
		curExtends = parent.Extends
	}

	merged := ProfileConfig{
		ID:     cfg.ID,
		Parse:  medparse.DefaultParseOptions(),
		Fields: make(map[string]FieldRule),
	}

	// Apply from base ancestor down to leaf child.
	for i := len(chain) - 1; i >= 0; i-- {
		layer := chain[i]
		if merged.ID == "" && layer.ID != "" {
			merged.ID = layer.ID
		}
		merged.Parse = mergeParseOptions(merged.Parse, layer.Parse)
		for k, r := range layer.Fields {
			cpRule := r
			if r.Paths != nil {
				cpRule.Paths = append([]string(nil), r.Paths...)
			}
			merged.Fields[k] = cpRule
		}
	}

	return merged, nil
}

func mergeParseOptions(base, override medparse.ParseOptions) medparse.ParseOptions {
	out := base
	if override.Charset != "" {
		out.Charset = override.Charset
	}
	if override.MultiMSH != "" {
		out.MultiMSH = override.MultiMSH
	}
	if override.Escapes != "" {
		out.Escapes = override.Escapes
	}
	if override.DefaultLocationName != "" {
		out.DefaultLocationName = override.DefaultLocationName
		out.DefaultLocation = nil
	}
	if override.DefaultLocation != nil {
		out.DefaultLocation = override.DefaultLocation
	}
	if override.MaxMessageBytes != 0 {
		out.MaxMessageBytes = override.MaxMessageBytes
	}
	if override.MaxSegments != 0 {
		out.MaxSegments = override.MaxSegments
	}
	if override.MaxRepetitions != 0 {
		out.MaxRepetitions = override.MaxRepetitions
	}
	if len(override.RequiredSegments) > 0 {
		if out.RequiredSegments == nil {
			out.RequiredSegments = make(map[string][]string, len(override.RequiredSegments))
		}
		for k, segs := range override.RequiredSegments {
			out.RequiredSegments[k] = append([]string(nil), segs...)
		}
	}
	return out
}

func computeProfileHash(id string, parseOpts medparse.ParseOptions, sortedKeys []string, fields map[string]FieldRule) (string, error) {
	type canonicalKV struct {
		Key  string    `json:"key"`
		Rule FieldRule `json:"rule"`
	}
	type canonicalSegRule struct {
		Type string   `json:"type"`
		Segs []string `json:"segs"`
	}
	type canonicalProfile struct {
		ID               string                `json:"id"`
		Charset          medparse.CharsetPolicy `json:"charset"`
		MultiMSH         medparse.MultiMSHPolicy `json:"multi_msh"`
		Escapes          medparse.EscapePolicy  `json:"escapes"`
		DefaultTimezone  string                `json:"default_timezone"`
		MaxMessageBytes  int                   `json:"max_message_bytes"`
		MaxSegments      int                   `json:"max_segments"`
		MaxRepetitions   int                   `json:"max_repetitions"`
		RequiredSegments []canonicalSegRule    `json:"required_segments,omitempty"`
		Fields           []canonicalKV         `json:"fields"`
	}

	reqKeys := make([]string, 0, len(parseOpts.RequiredSegments))
	for k := range parseOpts.RequiredSegments {
		reqKeys = append(reqKeys, k)
	}
	sort.Strings(reqKeys)
	reqRules := make([]canonicalSegRule, len(reqKeys))
	for i, k := range reqKeys {
		reqRules[i] = canonicalSegRule{
			Type: k,
			Segs: parseOpts.RequiredSegments[k],
		}
	}

	fieldList := make([]canonicalKV, len(sortedKeys))
	for i, k := range sortedKeys {
		r := fields[k]
		if r.NullPolicy == "" {
			r.NullPolicy = NullPreserve
		}
		fieldList[i] = canonicalKV{Key: k, Rule: r}
	}

	canon := canonicalProfile{
		ID:               id,
		Charset:          parseOpts.Charset,
		MultiMSH:         parseOpts.MultiMSH,
		Escapes:          parseOpts.Escapes,
		DefaultTimezone:  parseOpts.DefaultLocationName,
		MaxMessageBytes:  parseOpts.MaxMessageBytes,
		MaxSegments:      parseOpts.MaxSegments,
		MaxRepetitions:   parseOpts.MaxRepetitions,
		RequiredSegments: reqRules,
		Fields:           fieldList,
	}

	b, err := json.Marshal(canon)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
