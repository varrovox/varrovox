package cli

import (
	"fmt"
	"strconv"
	"strings"
)

// FlagKind identifies the value type of a CLI flag.
type FlagKind int

const (
	FlagBool FlagKind = iota
	FlagString
	FlagInt
	FlagFloat
	FlagStringSlice
)

type flagDef struct {
	Name   string
	Short  string
	Kind   FlagKind
	Usage  string
	Bool   *bool
	Str    *string
	Int    *int
	Float  *float64
	Slice  *[]string
	Set    bool
}

// FlagSet is a zero-dependency interspersed flag parser that accepts flags
// before or after positional arguments (stopping strictly at "--"), supports
// repeatable string flags, and tracks explicitly set flags via Changed().
type FlagSet struct {
	name    string
	defs    []*flagDef
	byName  map[string]*flagDef
	byShort map[string]*flagDef
	args    []string
}

func NewFlagSet(name string) *FlagSet {
	return &FlagSet{
		name:    name,
		byName:  map[string]*flagDef{},
		byShort: map[string]*flagDef{},
	}
}

func (fs *FlagSet) add(d *flagDef) {
	fs.defs = append(fs.defs, d)
	fs.byName[d.Name] = d
	if d.Short != "" {
		fs.byShort[d.Short] = d
	}
}

func (fs *FlagSet) Bool(p *bool, name, short string, def bool, usage string) {
	*p = def
	fs.add(&flagDef{Name: name, Short: short, Kind: FlagBool, Usage: usage, Bool: p})
}

func (fs *FlagSet) String(p *string, name, short, def, usage string) {
	*p = def
	fs.add(&flagDef{Name: name, Short: short, Kind: FlagString, Usage: usage, Str: p})
}

func (fs *FlagSet) Int(p *int, name, short string, def int, usage string) {
	*p = def
	fs.add(&flagDef{Name: name, Short: short, Kind: FlagInt, Usage: usage, Int: p})
}

func (fs *FlagSet) Float(p *float64, name, short string, def float64, usage string) {
	*p = def
	fs.add(&flagDef{Name: name, Short: short, Kind: FlagFloat, Usage: usage, Float: p})
}

func (fs *FlagSet) StringSlice(p *[]string, name, short, usage string) {
	fs.add(&flagDef{Name: name, Short: short, Kind: FlagStringSlice, Usage: usage, Slice: p})
}

func (fs *FlagSet) Changed(name string) bool {
	if d, ok := fs.byName[name]; ok {
		return d.Set
	}
	return false
}

func (fs *FlagSet) Args() []string {
	return fs.args
}

func (fs *FlagSet) lookup(tok string) (*flagDef, string, bool, error) {
	if strings.HasPrefix(tok, "--") {
		rest := tok[2:]
		name := rest
		val := ""
		hasEq := false
		if eq := strings.IndexByte(rest, '='); eq >= 0 {
			name = rest[:eq]
			val = rest[eq+1:]
			hasEq = true
		}
		d, ok := fs.byName[name]
		if !ok {
			return nil, "", false, &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown flag: --%s", name)}
		}
		return d, val, hasEq, nil
	}
	rest := tok[1:]
	name := rest
	val := ""
	hasEq := false
	if eq := strings.IndexByte(rest, '='); eq >= 0 {
		name = rest[:eq]
		val = rest[eq+1:]
		hasEq = true
	}
	d, ok := fs.byShort[name]
	if !ok {
		return nil, "", false, &CLIError{Code: ExitUsage, Message: fmt.Sprintf("unknown flag: -%s", name)}
	}
	return d, val, hasEq, nil
}

func (fs *FlagSet) assign(d *flagDef, val string) error {
	switch d.Kind {
	case FlagBool:
		b, err := strconv.ParseBool(val)
		if err != nil {
			return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("invalid boolean value %q for --%s", val, d.Name)}
		}
		*d.Bool = b
	case FlagString:
		*d.Str = val
	case FlagInt:
		n, err := strconv.Atoi(val)
		if err != nil {
			return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("invalid integer value %q for --%s", val, d.Name)}
		}
		*d.Int = n
	case FlagFloat:
		f, err := strconv.ParseFloat(val, 64)
		if err != nil {
			return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("invalid number %q for --%s", val, d.Name)}
		}
		*d.Float = f
	case FlagStringSlice:
		*d.Slice = append(*d.Slice, val)
	}
	d.Set = true
	return nil
}

// Parse parses interspersed flags and positional args.
func (fs *FlagSet) Parse(argv []string) error {
	fs.args = nil
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		if tok == "--" {
			fs.args = append(fs.args, argv[i+1:]...)
			break
		}
		if tok == "-" || !strings.HasPrefix(tok, "-") {
			fs.args = append(fs.args, tok)
			continue
		}
		// Treat negative numbers (e.g. -1, -0.5) as positional unless a short flag matches.
		if len(tok) > 1 && tok[0] == '-' && tok[1] != '-' {
			if _, ok := fs.byShort[tok[1:]]; !ok {
				if _, err := strconv.ParseFloat(tok, 64); err == nil {
					fs.args = append(fs.args, tok)
					continue
				}
			}
		}
		d, val, hasEq, err := fs.lookup(tok)
		if err != nil {
			return err
		}
		if d.Kind == FlagBool {
			if hasEq {
				if err := fs.assign(d, val); err != nil {
					return err
				}
			} else {
				*d.Bool = true
				d.Set = true
			}
			continue
		}
		if !hasEq {
			if i+1 >= len(argv) {
				return &CLIError{Code: ExitUsage, Message: fmt.Sprintf("flag --%s requires a value", d.Name)}
			}
			i++
			val = argv[i]
		}
		if err := fs.assign(d, val); err != nil {
			return err
		}
	}
	return nil
}

// FormatUsage returns a neatly aligned flag help block.
func (fs *FlagSet) FormatUsage() string {
	var b strings.Builder
	for _, d := range fs.defs {
		if d.Name == "help" {
			continue
		}
		left := "--" + d.Name
		if d.Short != "" {
			left = "-" + d.Short + ", " + left
		}
		switch d.Kind {
		case FlagString:
			left += " <string>"
		case FlagInt:
			left += " <int>"
		case FlagFloat:
			left += " <number>"
		case FlagStringSlice:
			left += " <value>"
		}
		fmt.Fprintf(&b, "  %-28s %s\n", left, d.Usage)
	}
	return b.String()
}

// GlobalOpts holds flags recognized anywhere in any command invocation.
type GlobalOpts struct {
	Profile        string
	URL            string
	Token          string
	CFClientID     string
	CFClientSecret string
	JSON           bool
	Table          bool
	Fields         string
	DryRun         bool
	Quiet          bool
	Help           bool
}

// extractGlobalFlags strips global flags from argv (stopping at "--") and returns
// the parsed GlobalOpts plus the remaining tokens in their original order.
func extractGlobalFlags(argv []string) (GlobalOpts, []string, error) {
	var g GlobalOpts
	var rest []string

	valueFlags := map[string]*string{
		"profile":          &g.Profile,
		"url":              &g.URL,
		"token":            &g.Token,
		"cf-client-id":     &g.CFClientID,
		"cf-client-secret": &g.CFClientSecret,
		"fields":           &g.Fields,
	}
	boolFlags := map[string]*bool{
		"json":    &g.JSON,
		"table":   &g.Table,
		"dry-run": &g.DryRun,
		"quiet":   &g.Quiet,
		"help":    &g.Help,
	}

	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		if tok == "--" {
			rest = append(rest, argv[i:]...)
			break
		}
		if tok == "-h" {
			g.Help = true
			continue
		}
		if tok == "-q" {
			g.Quiet = true
			continue
		}
		if !strings.HasPrefix(tok, "--") || tok == "--" {
			rest = append(rest, tok)
			continue
		}
		raw := tok[2:]
		name := raw
		val := ""
		hasEq := false
		if eq := strings.IndexByte(raw, '='); eq >= 0 {
			name = raw[:eq]
			val = raw[eq+1:]
			hasEq = true
		}
		if bp, ok := boolFlags[name]; ok {
			if hasEq {
				b, err := strconv.ParseBool(val)
				if err != nil {
					return g, nil, &CLIError{Code: ExitUsage, Message: fmt.Sprintf("invalid boolean %q for --%s", val, name)}
				}
				*bp = b
			} else {
				*bp = true
			}
			continue
		}
		if sp, ok := valueFlags[name]; ok {
			if !hasEq {
				if i+1 >= len(argv) {
					return g, nil, &CLIError{Code: ExitUsage, Message: fmt.Sprintf("flag --%s requires a value", name)}
				}
				i++
				val = argv[i]
			}
			*sp = val
			continue
		}
		rest = append(rest, tok)
	}
	return g, rest, nil
}
