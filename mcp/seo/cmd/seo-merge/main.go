// Command seo-merge combines the databases of several project-scoped SEO
// installs into one database for a single global install.
//
//	seo-merge -out merged.db [-project old=new ...] base.db other.db ...
//
// The first database is the base and keeps its ids. Every source must be at
// the same migration version; the global install runs the remaining
// migrations (012 shares the data) when it boots on the merged file.
// Sources are opened read-only.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

type projectFlags map[string]string

func (p projectFlags) String() string { return fmt.Sprint(map[string]string(p)) }
func (p projectFlags) Set(v string) error {
	oldID, newID, ok := strings.Cut(v, "=")
	if !ok || strings.TrimSpace(oldID) == "" || strings.TrimSpace(newID) == "" {
		return fmt.Errorf("want old=new, got %q", v)
	}
	p[strings.TrimSpace(oldID)] = strings.TrimSpace(newID)
	return nil
}

func main() {
	out := flag.String("out", "", "output database (must not exist)")
	projects := projectFlags{}
	flag.Var(projects, "project", "rename a project id: old=new (repeatable)")
	flag.Parse()
	if *out == "" || flag.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "usage: seo-merge -out merged.db [-project old=new ...] base.db other.db ...")
		os.Exit(2)
	}
	report, err := Merge(Options{Sources: flag.Args(), Output: *out, ProjectMap: projects})
	if err != nil {
		fmt.Fprintln(os.Stderr, "seo-merge:", err)
		os.Exit(1)
	}
	fmt.Printf("migrations: %d (last %s)\n", len(report.Migrations), report.Migrations[len(report.Migrations)-1])
	for p, src := range report.Projects {
		name := p
		if n, ok := projects[p]; ok {
			name = p + " -> " + n
		}
		fmt.Printf("project %s from %s\n", name, src)
	}
	fmt.Printf("%-26s %s %8s %7s %8s\n", "table", strings.Repeat(" ", 0)+"sources", "output", "reused", "dropped")
	for _, t := range report.Tables {
		parts := make([]string, len(t.Sources))
		for i, n := range t.Sources {
			parts[i] = fmt.Sprint(n)
		}
		fmt.Printf("%-26s %-20s %8d %7d %8d\n", t.Table, strings.Join(parts, "+"), t.Output, t.Reused, t.Dropped)
	}
	fmt.Println("foreign_key_check: clean; integrity_check: ok")
}
