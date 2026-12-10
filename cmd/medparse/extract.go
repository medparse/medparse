package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/medparse/medparse/mapping"
)

type extractFieldDTO struct {
	Text        string `json:"text"`
	State       string `json:"state"`
	MatchedPath string `json:"matched_path,omitempty"`
}

type extractGroupDTO struct {
	GroupIndex int                        `json:"group_index"`
	Fields     map[string]extractFieldDTO `json:"fields"`
}

type extractFieldsOutputDTO struct {
	ProfileID   string                     `json:"profile_id"`
	ProfileHash string                     `json:"profile_hash"`
	Fields      map[string]extractFieldDTO `json:"fields"`
}

type extractGroupsOutputDTO struct {
	ProfileID   string            `json:"profile_id"`
	ProfileHash string            `json:"profile_hash"`
	Groups      []extractGroupDTO `json:"groups"`
}

func runExtract(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("extract", flag.ContinueOnError)
	fs.SetOutput(stderr)

	preset := fs.String("preset", "", "Built-in EHR mapping preset: hl7_default, epic, cerner, meditech (default \"hl7_default\")")
	profilePath := fs.String("profile", "", "Path to a JSON mapping.ProfileConfig file")
	groups := fs.Bool("groups", false, "Extract fields per PID patient group")
	format := fs.String("format", "json", "Output format: json or tsv")
	pf := registerParseFlags(fs)

	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage:
  medparse extract [options] [file]

Options:
  -preset string     Built-in preset: hl7_default, epic, cerner, meditech (default "hl7_default")
  -profile string    Path to a JSON mapping profile file
  -groups            Extract per PID patient group
  -format string     Output format: json or tsv (default "json")
  -strict-utf8       Reject inputs containing invalid UTF-8 bytes
  -strict-escapes    Reject malformed or unrecognized HL7 escape sequences
  -tz string         Default IANA timezone for timestamps without offsets
  -max-bytes int     Maximum message size in bytes (0 uses default 10 MiB)

Arguments:
  [file]             Path to HL7 file (reads from stdin if omitted or '-')

Examples:
  cat msg.hl7 | medparse extract --preset epic
  medparse extract --profile tenant.json --groups msg.hl7
  cat msg.hl7 | medparse extract --preset cerner --format tsv
`)
	}

	if err := fs.Parse(args); err != nil {
		return err
	}

	outFmt := strings.ToLower(strings.TrimSpace(*format))
	if outFmt != "json" && outFmt != "tsv" {
		return fmt.Errorf("unsupported format %q: must be json or tsv", *format)
	}

	if *preset != "" && *profilePath != "" {
		return fmt.Errorf("cannot specify both -preset and -profile")
	}

	var cfg mapping.ProfileConfig
	var err error
	if *profilePath != "" {
		cfg, err = mapping.LoadProfileConfig(*profilePath)
		if err != nil {
			return fmt.Errorf("failed to load profile: %w", err)
		}
	} else {
		presetName := *preset
		if presetName == "" {
			presetName = "hl7_default"
		}
		presets := mapping.DefaultPresets()
		pCfg, ok := presets[presetName]
		if !ok {
			return fmt.Errorf("unknown preset %q (available: hl7_default, epic, cerner, meditech)", presetName)
		}
		cfg = pCfg
	}

	pf.applyExplicit(fs, &cfg.Parse)

	prof, err := mapping.Compile(cfg)
	if err != nil {
		return fmt.Errorf("failed to compile mapping profile: %w", err)
	}

	parsedArgs := fs.Args()
	var filename string
	if len(parsedArgs) >= 1 {
		filename = parsedArgs[0]
	}

	data, err := readInput(filename, stdin)
	if err != nil {
		return fmt.Errorf("failed to read input: %w", err)
	}

	msg, err := prof.ParseBytes(data)
	if err != nil {
		return fmt.Errorf("failed to parse HL7 message: %w", err)
	}

	if *groups {
		patientGroups, err := msg.PatientGroups()
		if err != nil {
			return fmt.Errorf("failed to group patient segments: %w", err)
		}

		extractedGroups := make([]map[string]mapping.ExtractedValue, len(patientGroups))
		for i, g := range patientGroups {
			vals, err := prof.ExtractAllFromGroup(g.Group)
			if err != nil {
				return fmt.Errorf("extraction failed on patient group %d: %w", i, err)
			}
			extractedGroups[i] = vals
		}

		if outFmt == "tsv" {
			for i, vals := range extractedGroups {
				for _, k := range sortedKeys(vals) {
					v := vals[k]
					fmt.Fprintf(stdout, "%d\t%s\t%s\t%s\n", i, k, v.State.String(), v.Text)
				}
			}
			return nil
		}

		dtoGroups := make([]extractGroupDTO, len(extractedGroups))
		for i, vals := range extractedGroups {
			dtoGroups[i] = extractGroupDTO{
				GroupIndex: i,
				Fields:     toFieldDTOs(vals),
			}
		}
		return writePrettyJSON(stdout, extractGroupsOutputDTO{
			ProfileID:   prof.ID(),
			ProfileHash: prof.Hash(),
			Groups:      dtoGroups,
		})
	}

	vals, err := prof.ExtractAll(msg)
	if err != nil {
		return fmt.Errorf("extraction failed: %w", err)
	}

	if outFmt == "tsv" {
		for _, k := range sortedKeys(vals) {
			v := vals[k]
			fmt.Fprintf(stdout, "%s\t%s\t%s\n", k, v.State.String(), v.Text)
		}
		return nil
	}

	return writePrettyJSON(stdout, extractFieldsOutputDTO{
		ProfileID:   prof.ID(),
		ProfileHash: prof.Hash(),
		Fields:      toFieldDTOs(vals),
	})
}

func toFieldDTOs(vals map[string]mapping.ExtractedValue) map[string]extractFieldDTO {
	out := make(map[string]extractFieldDTO, len(vals))
	for k, v := range vals {
		out[k] = extractFieldDTO{
			Text:        v.Text,
			State:       v.State.String(),
			MatchedPath: v.MatchedPath,
		}
	}
	return out
}

func sortedKeys(vals map[string]mapping.ExtractedValue) []string {
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func writePrettyJSON(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to encode JSON output: %w", err)
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}
