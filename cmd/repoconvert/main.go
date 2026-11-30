package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	git "github.com/aosanya/mwanachama-backend-git"
	"github.com/aosanya/mwanachama-backend-shared/spec"
)

const (
	exitFailed = 1
	exitUsage  = 2
)

type options struct {
	specPath string
	instance string
	dryRun   bool
	oldFile  string
	agency   string
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, ok := parseOptions(args, stderr)
	if !ok {
		return exitUsage
	}
	s, err := loadSpec(opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailed
	}
	if opts.dryRun {
		err = dryRun(ctx, opts, s, stdout)
	} else {
		err = convert(ctx, opts, s, stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailed
	}
	return 0
}

func parseOptions(args []string, stderr io.Writer) (options, bool) {
	var opts options
	set := flag.NewFlagSet("repoconvert", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.StringVar(&opts.specPath, "spec", "", "the git spec the old file was written with")
	set.StringVar(&opts.instance, "instance", "", "the table prefix of the old file; read from the file when left out")
	set.BoolVar(&opts.dryRun, "dry-run", false, "only read the old file and report what a conversion would write")
	set.Usage = func() {
		fmt.Fprintln(stderr, "usage: repoconvert -spec <git spec> [-instance <prefix>] [-dry-run] <old file> <agency folder>")
		set.PrintDefaults()
	}
	if err := set.Parse(args); err != nil {
		return opts, false
	}
	if opts.specPath == "" || set.NArg() != 2 {
		set.Usage()
		return opts, false
	}
	opts.oldFile, opts.agency = set.Arg(0), set.Arg(1)
	return opts, true
}

func loadSpec(opts options) (*spec.Spec, error) {
	s, err := git.LoadSpec(opts.specPath)
	if err != nil {
		return nil, err
	}
	instance := opts.instance
	if instance == "" {
		if instance, err = git.OldRepositoryFileInstance(opts.oldFile); err != nil {
			return nil, fmt.Errorf("%s: %w", opts.oldFile, err)
		}
	}
	matched := *s
	matched.Instance = instance
	return &matched, nil
}

func dryRun(ctx context.Context, opts options, s *spec.Spec, stdout io.Writer) error {
	plan, err := git.InspectRepositoryFile(ctx, opts.oldFile, s)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "dry run of %s, nothing is written\n", opts.oldFile)
	fmt.Fprintf(stdout, "commits: %d\n", plan.Commits)
	fmt.Fprintf(stdout, "trees: %d\n", plan.Trees)
	fmt.Fprintf(stdout, "blobs: %d\n", plan.Blobs)
	fmt.Fprintf(stdout, "stubs: %d\n", plan.Stubs)
	fmt.Fprintf(stdout, "objects: %d\n", plan.Commits+plan.Trees+plan.Blobs)
	fmt.Fprintf(stdout, "bytes: %d\n", plan.BlobBytes)
	fmt.Fprintf(stdout, "objects files: %d\n", plan.ObjectsFiles)
	fmt.Fprintf(stdout, "hash failures: %d\n", len(plan.HashFailures))
	for _, sha := range plan.HashFailures {
		fmt.Fprintf(stdout, "hash failure: %s\n", sha)
	}
	return nil
}

func convert(ctx context.Context, opts options, s *spec.Spec, stdout io.Writer) error {
	entry, err := git.OldRepositoryFileEntry(ctx, opts.oldFile, s)
	if err != nil {
		return fmt.Errorf("%s: %w", opts.oldFile, err)
	}
	catalog := git.NewMemoryRepositoryCatalog()
	if err := catalog.Register(ctx, entry); err != nil {
		return err
	}
	converted, err := git.ConvertRepositoryFile(ctx, opts.oldFile, opts.agency, catalog, s)
	if err != nil {
		return fmt.Errorf("%s into %s: %w", opts.oldFile, opts.agency, err)
	}
	registered, err := catalog.Lookup(ctx, converted.ID)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "converted %s (%s)\n", converted.Name, converted.ID)
	fmt.Fprintf(stdout, "folder: %s\n", filepath.Join(opts.agency, converted.FolderName))
	var total int64
	for _, file := range converted.Files {
		fmt.Fprintf(stdout, "file: %s %d\n", file.Name, file.Bytes)
		total += file.Bytes
	}
	fmt.Fprintf(stdout, "files: %d, bytes: %d, blobs: %d, stubs: %d\n", len(converted.Files), total, converted.Blobs, converted.Stubs)
	fmt.Fprintf(stdout, "catalog entry to register: id %s, folder %s, size %d, last commit %s\n", registered.ID, registered.FolderName, registered.SizeBytes, registered.LastCommitAt)
	fmt.Fprintf(stdout, "the old file %s is kept\n", opts.oldFile)
	return nil
}
