package main

// Rules of the criteria R1–R4 (rules/criteria.json): what counts as a network channel (R1), as
// training (R2), as a model artifact (R3) and as an entry point with its thresholds (R4). The file
// only says what to look for; code_criteria.go reads the syntax tree and score_criteria.go judges.
// The section may appear in only one rules file.

import (
	"fmt"
	"regexp"
	"slices"
)

// Strengths of a training hit.
const (
	strong = "strong"
	weak   = "weak"
)

// CriteriaRules is the "criteria" section of a rules file.
type CriteriaRules struct {
	Network   NetworkRules      `json:"network"`
	MLImports map[string]string `json:"mlImports"` // machine learning and calculation libraries (R4.5)
	// TrainImports are the libraries that train a model (R2.2): the ones of MLImports without the calculation
	// ones (pandas, numpy, scipy). Empty: R2.2 reads MLImports.
	TrainImports map[string]string `json:"trainImports"`
	Training     []CallRule        `json:"training"`
	Artifact     ArtifactRules     `json:"artifact"`
	EntryPoint   EntryRules        `json:"entryPoint"`
	Rubric       RubricRules       `json:"rubric"` // the table of allowed and forbidden things, in Spanish (rubric_rules.go)
	Grade        GradeRules        `json:"grade"`  // the scale of the grade, 0 to 8 (grade_scale.go)

	netImports    map[string]*regexp.Regexp // by language: "python" or "js"
	netCalls      map[string]*regexp.Regexp
	sdkImports    map[string]*regexp.Regexp
	clientImports map[string]*regexp.Regexp
	dataSources   map[string]*regexp.Regexp
	mlLibs        map[string]*regexp.Regexp
	trainLibs     map[string]*regexp.Regexp
}

// NetworkRules (R1): which imports are network libraries and which bare calls open a connection.
type NetworkRules struct {
	ImportPatterns map[string]string `json:"importPatterns"`
	CallPatterns   map[string]string `json:"callPatterns"`
	SDK            map[string]string `json:"sdk"`         // imports of the platform SDK: the channel the data should use (R1.4)
	DataSources    map[string]string `json:"dataSources"` // imports of libraries that bring data from an outside service (maps, social networks, scrapers): any use is outside data (R1.1)
	Client         map[string]string `json:"client"`      // imports of the platform client (ApifyClient): for code that calls an Actor from outside, never inside one (R1.5)
	Verbs          []string          `json:"verbs"`       // methods that send a request when called on a client object

	verbs map[string]bool
}

// CallRule matches a call by the name of its callee. The first rule of a list that matches wins, so
// the narrow rules go before the general ones (the preprocessor fit before the model fit).
type CallRule struct {
	Name     string `json:"name"`
	Pattern  string `json:"pattern"`
	Strength string `json:"strength"` // training only: "strong" or "weak"
	NoArgs   bool   `json:"noArgs"`   // the call must have no arguments: model.train()
	Admitted bool   `json:"admitted"` // artifact loads only: loads one of the admitted formats (pickle, joblib)
	ArgIndex int    `json:"argIndex"` // artifact only: position of the path argument
	Receiver bool   `json:"receiver"` // artifact reads: the path is the object the method is called on (ruta.read_bytes())
	Note     string `json:"note"`

	re *regexp.Regexp
}

// ArtifactRules (R3): loads and saves of a model, and how the path they use is classified.
type ArtifactRules struct {
	Loads        []CallRule  `json:"loads"`
	Reads        []CallRule  `json:"reads"` // reads of the bytes of a file: the bytes are then loaded somewhere else (Unpickler)
	Saves        []CallRule  `json:"saves"`
	Formats      []string    `json:"formats"` // closed list of admitted artifact extensions (R3.1, R3.5)
	Guard        string      `json:"guard"`   // callee names that check that a file exists (R3.3)
	PathKeywords []string    `json:"pathKeywords"`
	PathClasses  []PathClass `json:"pathClasses"`

	kw      map[string]bool
	formats map[string]bool
	guard   *regexp.Regexp
}

// PathClass sorts the expanded text of a path argument into the first class whose pattern matches
// (an empty pattern matches everything, so it goes last). Rules limits the class to those loads.
type PathClass struct {
	Name    string   `json:"name"`
	Pattern string   `json:"pattern"`
	Rules   []string `json:"rules"`

	re *regexp.Regexp
}

// EntryRules (R4): how an entry point is recognized and the thresholds of its metrics.
type EntryRules struct {
	RouteDecorator   string     `json:"routeDecorator"`
	CLIDecorator     string     `json:"cliDecorator"`
	RouteCall        string     `json:"routeCall"`
	ServerStart      string     `json:"serverStart"`
	HandlerNames     string     `json:"handlerNames"`
	CloudHandlerName string     `json:"cloudHandlerNames"`
	Thresholds       Thresholds `json:"thresholds"`

	route, cli, routeCall, server, handlers, cloud *regexp.Regexp
}

// Thresholds (II.6): E5 is the number of logic lines of the entry file (R4.1), E4 the deepest loop
// nesting of any of its functions (R4.3), OwnFunctions the functions it defines besides the entry
// functions (R4.2) and MLLoopDepth the nesting of loops that, next to a machine learning library,
// asks for a review (R2.2).
type Thresholds struct {
	E5LogicLines int `json:"e5LogicLines"`
	E4LoopDepth  int `json:"e4LoopDepth"`
	OwnFunctions int `json:"ownFunctions"`
	MLLoopDepth  int `json:"mlLoopDepth"`
}

// langKeys are the languages of the per-language patterns.
var langKeys = []string{"python", "js"}

func (c *CriteriaRules) compile() error {
	if c == nil {
		return nil
	}
	c.Grade.fill()
	if err := c.Grade.check(); err != nil {
		return err
	}
	if err := c.Rubric.check(); err != nil {
		return err
	}
	var err error
	c.Network.verbs = toSet(c.Network.Verbs)
	if c.netImports, err = compileByLang("criteria.network.importPatterns", c.Network.ImportPatterns); err != nil {
		return err
	}
	if c.netCalls, err = compileByLang("criteria.network.callPatterns", c.Network.CallPatterns); err != nil {
		return err
	}
	if c.sdkImports, err = compileByLang("criteria.network.sdk", c.Network.SDK); err != nil {
		return err
	}
	if c.dataSources, err = compileByLang("criteria.network.dataSources", c.Network.DataSources); err != nil {
		return err
	}
	if c.clientImports, err = compileByLang("criteria.network.client", c.Network.Client); err != nil {
		return err
	}
	if c.mlLibs, err = compileByLang("criteria.mlImports", c.MLImports); err != nil {
		return err
	}
	if c.trainLibs, err = compileByLang("criteria.trainImports", c.TrainImports); err != nil {
		return err
	}
	if len(c.TrainImports) == 0 {
		c.trainLibs = c.mlLibs
	}
	for _, group := range []struct {
		name  string
		rules []CallRule
	}{{"training", c.Training}, {"artifact.loads", c.Artifact.Loads}, {"artifact.reads", c.Artifact.Reads}, {"artifact.saves", c.Artifact.Saves}} {
		seen := map[string]bool{}
		for i := range group.rules {
			r := &group.rules[i]
			if r.Name == "" || seen[r.Name] {
				return fmt.Errorf("criteria.%s: rule names must be set and unique (%q)", group.name, r.Name)
			}
			seen[r.Name] = true
			if r.re, err = regexp.Compile(r.Pattern); err != nil {
				return fmt.Errorf("criteria.%s: rule %q: %w", group.name, r.Name, err)
			}
			if group.name == "training" && !slices.Contains([]string{strong, weak}, r.Strength) {
				return fmt.Errorf("criteria.training: rule %q: strength must be %q or %q", r.Name, strong, weak)
			}
		}
	}
	c.Artifact.kw = toSet(c.Artifact.PathKeywords)
	c.Artifact.formats = toSet(c.Artifact.Formats)
	if c.Artifact.Guard != "" {
		if c.Artifact.guard, err = regexp.Compile(c.Artifact.Guard); err != nil {
			return fmt.Errorf("criteria.artifact.guard: %w", err)
		}
	}
	for i := range c.Artifact.PathClasses {
		pc := &c.Artifact.PathClasses[i]
		if pc.Name == "" {
			return fmt.Errorf("criteria.artifact.pathClasses: a class has no name")
		}
		if pc.Pattern != "" {
			if pc.re, err = regexp.Compile(pc.Pattern); err != nil {
				return fmt.Errorf("criteria.artifact.pathClasses: class %q: %w", pc.Name, err)
			}
		}
	}
	e := &c.EntryPoint
	for _, f := range []struct {
		name string
		src  string
		dst  **regexp.Regexp
	}{
		{"routeDecorator", e.RouteDecorator, &e.route}, {"cliDecorator", e.CLIDecorator, &e.cli},
		{"routeCall", e.RouteCall, &e.routeCall}, {"serverStart", e.ServerStart, &e.server},
		{"handlerNames", e.HandlerNames, &e.handlers}, {"cloudHandlerNames", e.CloudHandlerName, &e.cloud},
	} {
		if f.src == "" {
			continue // an empty pattern never matches
		}
		if *f.dst, err = regexp.Compile(f.src); err != nil {
			return fmt.Errorf("criteria.entryPoint.%s: %w", f.name, err)
		}
	}
	t := e.Thresholds
	if t.E5LogicLines < 0 || t.E4LoopDepth < 0 || t.OwnFunctions < 0 || t.MLLoopDepth < 0 {
		return fmt.Errorf("criteria.entryPoint.thresholds cannot be negative")
	}
	return nil
}

func compileByLang(what string, patterns map[string]string) (map[string]*regexp.Regexp, error) {
	out := map[string]*regexp.Regexp{}
	for lang, p := range patterns {
		if !slices.Contains(langKeys, lang) {
			return nil, fmt.Errorf("%s: unknown language %q (use python or js)", what, lang)
		}
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", what, lang, err)
		}
		out[lang] = re
	}
	return out, nil
}

// firstMatch returns the first rule whose pattern matches any of the names. argc is the number of
// arguments of the call, for the rules that need an empty call.
func firstMatch(rules []CallRule, argc int, names ...string) *CallRule {
	for i := range rules {
		if rules[i].NoArgs && argc != 0 {
			continue
		}
		for _, n := range names {
			if n != "" && rules[i].re.MatchString(n) {
				return &rules[i]
			}
		}
	}
	return nil
}

// classOf returns the path class of the text. rule is the name of the load or save that read it.
func (a *ArtifactRules) classOf(rule, text string) string {
	for _, pc := range a.PathClasses {
		if len(pc.Rules) > 0 && !slices.Contains(pc.Rules, rule) {
			continue
		}
		if pc.re == nil || pc.re.MatchString(text) {
			return pc.Name
		}
	}
	return "dynamic"
}
