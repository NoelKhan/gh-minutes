package report

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// JSON writes the report as indented JSON.
func (r *Report) JSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// Text writes the human-readable report.
func (r *Report) Text(w io.Writer) error {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	top := r.top
	if top <= 0 {
		top = 8
	}
	p("gh-minutes  %s (UTC), as of %s\n", r.Month, r.AsOf.Format("2006-01-02 15:04"))
	var names []string
	for _, rs := range r.Repos {
		names = append(names, fmt.Sprintf("%s (%s)", rs.Name, rs.Visibility))
	}
	p("repos: %s\n", strings.Join(names, ", "))
	p("runs %d, jobs %d, multipliers %s\n\n", r.Totals.Runs, r.Totals.Jobs, r.Multipliers)

	f := r.Forecast
	if r.Quota > 0 {
		p("Billed minutes  %s of %s included (%.0f%%)\n", num(r.Totals.Billed), num(r.Quota), r.Totals.Billed/r.Quota*100)
	} else {
		p("Billed minutes  %s\n", num(r.Totals.Billed))
	}
	if f.Complete {
		p("Month complete  %s billed\n", num(f.MonthToDate))
	} else {
		p("Forecast        %s at month end (%.0f%% of quota): linear %s, last-7-day rate %s\n",
			num(f.Headline), f.QuotaPct, num(f.Linear), num(f.Recent))
		switch f.CrossesOn {
		case "":
		case "already":
			p("                quota already used up\n")
		default:
			p("                at the recent rate the quota runs out on %s\n", f.CrossesOn)
		}
	}
	if len(r.Totals.Free) > 0 {
		var parts []string
		for _, k := range sortedKeys(r.Totals.Free) {
			parts = append(parts, fmt.Sprintf("%s %s", k, num(float64(r.Totals.Free[k]))))
		}
		p("Free minutes    %s (raw, not billed)\n", strings.Join(parts, ", "))
	}
	if r.Invoice != nil {
		p("Invoice check   estimate %s vs actual %s: %+.1f%%\n", num(r.Invoice.Estimate), num(r.Invoice.Actual), r.Invoice.ErrorPct)
	}

	table(w, "By workflow", r.ByWorkflow, top, r.Totals.Billed)
	table(w, "By job", r.ByJob, top, r.Totals.Billed)
	table(w, "By trigger", r.ByTrigger, top, r.Totals.Billed)
	table(w, "By runner", r.ByOS, top, r.Totals.Billed)

	p("\nFindings (estimated saving this month)\n")
	var shown, quiet int
	var total float64
	for _, fd := range r.Findings {
		if uninformative(fd) {
			continue
		}
		total += fd.Saving
		if fd.Saving <= 0 {
			quiet++
			continue
		}
		if shown >= top {
			continue
		}
		shown++
		jobs := ""
		if len(fd.Jobs) > 0 {
			jobs = " [" + strings.Join(fd.Jobs, ", ") + "]"
		}
		p("  %6s min  %-22s %s%s\n", num(fd.Saving), fd.Rule, fd.Workflow, jobs)
		p("              %s\n", fd.Evidence)
		p("              fix: %s\n", fd.Fix)
	}
	if shown == 0 {
		p("  no measurable savings this month\n")
	}
	if quiet > 0 {
		byRule := map[string]int{}
		for _, fd := range r.Findings {
			if fd.Saving <= 0 && !uninformative(fd) {
				byRule[fd.Rule]++
			}
		}
		var parts []string
		for _, k := range sortedKeys(byRule) {
			parts = append(parts, fmt.Sprintf("%s x%d", k, byRule[k]))
		}
		p("  plus %d hits with no measured saving yet: %s (see --json)\n", quiet, strings.Join(parts, ", "))
	}
	if total > 0 {
		p("  total %s min (rules can overlap, so this is an upper bound)\n", num(total))
	}
	r.checks(p, top)
	for _, wn := range r.Warnings {
		p("warning: %s\n", wn)
	}
	return nil
}

// uninformative findings are about what a check tells you, not about saving minutes.
func uninformative(f Finding) bool { return f.Rule == RuleAlwaysRed || f.Rule == RuleHiddenFailure }

func (r *Report) checks(p func(string, ...any), top int) {
	n := 0
	for _, fd := range r.Findings {
		if !uninformative(fd) {
			continue
		}
		if n++; n == 1 {
			p("\nChecks that tell you nothing (minutes they cost this month)\n")
		}
		if n > top {
			continue
		}
		p("  %6s min  %-22s %s [%s]\n", num(fd.Cost), fd.Rule, fd.Repo+"/"+fd.Workflow, strings.Join(fd.Jobs, ", "))
		p("              %s\n", fd.Evidence)
		p("              fix: %s\n", fd.Fix)
	}
	if n > top {
		p("  plus %d more (see --json)\n", n-top)
	}
}

func table(w io.Writer, title string, lines []Line, top int, total float64) {
	if len(lines) == 0 {
		return
	}
	_, _ = fmt.Fprintf(w, "\n%s\n", title)
	width := 0
	for i, l := range lines {
		if i < top && len(l.Key) > width {
			width = len(l.Key)
		}
	}
	width = min(width, 60)
	for i, l := range lines {
		if i == top {
			rest := 0.0
			for _, x := range lines[top:] {
				rest += x.Billed
			}
			_, _ = fmt.Fprintf(w, "  %-*s %8s\n", width, fmt.Sprintf("(%d more)", len(lines)-top), num(rest))
			break
		}
		pct := 0.0
		if total > 0 {
			pct = l.Billed / total * 100
		}
		_, _ = fmt.Fprintf(w, "  %-*s %8s  %3.0f%%  %4d jobs\n", width, trunc(l.Key, width), num(l.Billed), pct, l.Jobs)
	}
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// num formats minutes with thousands separators and at most one decimal.
func num(f float64) string {
	s := fmt.Sprintf("%.1f", f)
	s = strings.TrimSuffix(s, ".0")
	intPart, frac, _ := strings.Cut(s, ".")
	neg := strings.HasPrefix(intPart, "-")
	intPart = strings.TrimPrefix(intPart, "-")
	var b strings.Builder
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	out := b.String()
	if frac != "" {
		out += "." + frac
	}
	if neg {
		out = "-" + out
	}
	return out
}
