package berth

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// RunScript executes a script against a new cluster and writes the results to
// w. A script has one command per line; blank lines and lines starting with "#"
// are ignored:
//
//	node NAME [cpu=N] [mem=N] [label=K:V]... [taint=T]... [cordon]
//	update NAME ...            like node; replaces the node
//	remove NAME                removes a node
//	pod NAME [cpu=N] [mem=N] [prio=N] [grace=N] [gang=NAME] [label=K:V]...
//	         [select=K:V]... [tolerate=T]... [affinity=KEY,SELECTOR]...
//	         [anti=KEY,SELECTOR]... [spread=KEY,SKEW,SELECTOR[,MINDOMAINS]]...
//	delete NAME                deletes a pod
//	gang NAME [min=N] [prio=N]
//	ungang NAME                deletes a gang
//	advance N                  lets N ticks pass
//	settle                     schedules and prints what happened
//	show                       prints the nodes and pods
//
// A SELECTOR is a list of K:V pairs joined with "+" and may be empty.
//
// A command the cluster refuses is reported in the output and the script goes
// on. A line that cannot be understood stops it with an error.
func RunScript(r io.Reader, w io.Writer) error {
	c := New()
	out := bufio.NewWriter(w)
	lines := bufio.NewScanner(r)
	for number := 1; lines.Scan(); number++ {
		fields := strings.Fields(lines.Text())
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		refused, err := runCommand(c, out, fields[0], fields[1:])
		if err != nil {
			return errors.Join(fmt.Errorf("line %d: %w", number, err), out.Flush())
		}
		if refused != nil {
			fmt.Fprintf(out, "line %d: %v\n", number, refused)
		}
	}
	return errors.Join(lines.Err(), out.Flush())
}

// runCommand runs one command. refused is the error of the cluster, err one of
// the script itself.
func runCommand(c *Cluster, w io.Writer, command string, args []string) (refused, err error) {
	switch command {
	case "settle", "show":
		if len(args) != 0 {
			return nil, fmt.Errorf("%s takes no arguments", command)
		}
		if command == "settle" {
			printEvents(w, c.Settle())
		} else {
			printState(w, c)
		}
		return nil, nil
	}

	if len(args) == 0 {
		return nil, fmt.Errorf("%s: missing argument", command)
	}
	name, options := args[0], args[1:]

	switch command {
	case "node", "update":
		n, err := parseNode(name, options)
		if err != nil {
			return nil, err
		}
		if command == "node" {
			return c.AddNode(n), nil
		}
		return c.UpdateNode(n), nil
	case "pod":
		p, err := parsePod(name, options)
		if err != nil {
			return nil, err
		}
		return c.CreatePod(p), nil
	case "gang":
		g, err := parseGang(name, options)
		if err != nil {
			return nil, err
		}
		return c.CreateGang(g), nil
	}

	// The remaining commands take exactly one argument.
	if len(options) != 0 {
		return nil, fmt.Errorf("%s takes one argument", command)
	}
	switch command {
	case "remove":
		return c.RemoveNode(name), nil
	case "delete":
		return c.DeletePod(name), nil
	case "ungang":
		return c.DeleteGang(name), nil
	case "advance":
		ticks, err := strconv.Atoi(name)
		if err != nil {
			return nil, fmt.Errorf("advance: %q is not a number", name)
		}
		return c.Advance(ticks), nil
	}
	return nil, fmt.Errorf("unknown command %q", command)
}

func parseNode(name string, options []string) (Node, error) {
	n := Node{Name: name, Labels: map[string]string{}}
	for _, option := range options {
		key, value, hasValue := strings.Cut(option, "=")
		var err error
		switch {
		case key == "cordon" && !hasValue:
			n.Cordoned = true
		case key == "cpu":
			n.CPU, err = strconv.Atoi(value)
		case key == "mem":
			n.Memory, err = strconv.Atoi(value)
		case key == "label":
			err = parsePair(n.Labels, value)
		case key == "taint":
			n.Taints = append(n.Taints, value)
		default:
			err = errors.New("unknown option")
		}
		if err != nil {
			return Node{}, fmt.Errorf("%q: %w", option, err)
		}
	}
	return n, nil
}

func parsePod(name string, options []string) (Pod, error) {
	p := Pod{Name: name, Labels: map[string]string{}, NodeSelector: map[string]string{}}
	for _, option := range options {
		key, value, _ := strings.Cut(option, "=")
		var err error
		switch key {
		case "cpu":
			p.CPU, err = strconv.Atoi(value)
		case "mem":
			p.Memory, err = strconv.Atoi(value)
		case "prio":
			p.Priority, err = strconv.Atoi(value)
		case "grace":
			p.Grace, err = strconv.Atoi(value)
		case "gang":
			p.Gang = value
		case "label":
			err = parsePair(p.Labels, value)
		case "select":
			err = parsePair(p.NodeSelector, value)
		case "tolerate":
			p.Tolerations = append(p.Tolerations, value)
		case "affinity":
			err = parseTerm(&p.Affinity, value)
		case "anti":
			err = parseTerm(&p.AntiAffinity, value)
		case "spread":
			err = parseSpread(&p.Spread, value)
		default:
			err = errors.New("unknown option")
		}
		if err != nil {
			return Pod{}, fmt.Errorf("%q: %w", option, err)
		}
	}
	return p, nil
}

func parseGang(name string, options []string) (Gang, error) {
	g := Gang{Name: name}
	for _, option := range options {
		key, value, _ := strings.Cut(option, "=")
		var err error
		switch key {
		case "min":
			g.MinMember, err = strconv.Atoi(value)
		case "prio":
			g.Priority, err = strconv.Atoi(value)
		default:
			err = errors.New("unknown option")
		}
		if err != nil {
			return Gang{}, fmt.Errorf("%q: %w", option, err)
		}
	}
	return g, nil
}

// parsePair adds a K:V pair to the map.
func parsePair(into map[string]string, pair string) error {
	key, value, ok := strings.Cut(pair, ":")
	if !ok {
		return errors.New("want KEY:VALUE")
	}
	into[key] = value
	return nil
}

func parseSelector(text string) (map[string]string, error) {
	selector := map[string]string{}
	if text == "" {
		return selector, nil
	}
	for _, pair := range strings.Split(text, "+") {
		if err := parsePair(selector, pair); err != nil {
			return nil, err
		}
	}
	return selector, nil
}

func parseTerm(into *[]Term, text string) error {
	key, rest, ok := strings.Cut(text, ",")
	if !ok {
		return errors.New("want KEY,SELECTOR")
	}
	selector, err := parseSelector(rest)
	if err != nil {
		return err
	}
	*into = append(*into, Term{Selector: selector, TopologyKey: key})
	return nil
}

func parseSpread(into *[]Spread, text string) error {
	parts := strings.Split(text, ",")
	if len(parts) != 3 && len(parts) != 4 {
		return errors.New("want KEY,SKEW,SELECTOR[,MINDOMAINS]")
	}
	s := Spread{TopologyKey: parts[0]}
	var err error
	if s.MaxSkew, err = strconv.Atoi(parts[1]); err != nil {
		return err
	}
	if s.Selector, err = parseSelector(parts[2]); err != nil {
		return err
	}
	if len(parts) == 4 {
		if s.MinDomains, err = strconv.Atoi(parts[3]); err != nil {
			return err
		}
	}
	*into = append(*into, s)
	return nil
}

func printEvents(w io.Writer, events []Event) {
	if len(events) == 0 {
		fmt.Fprintln(w, "nothing to do")
		return
	}
	for _, e := range events {
		fmt.Fprintf(w, "%s %s %s\n", e.Kind, e.Pod, e.Node)
	}
}

func printState(w io.Writer, c *Cluster) {
	fmt.Fprintf(w, "time %d\n", c.Now())
	for _, n := range c.Nodes() {
		fmt.Fprintf(w, "node %s free cpu=%d mem=%d\n", n.Name, n.FreeCPU, n.FreeMemory)
	}
	for _, p := range c.Pods() {
		fmt.Fprintf(w, "pod %s %s", p.Name, p.Phase)
		if p.Node != "" {
			fmt.Fprintf(w, " on %s", p.Node)
		}
		if p.Nominated != "" {
			fmt.Fprintf(w, " nominated to %s", p.Nominated)
		}
		fmt.Fprintln(w)
	}
}
