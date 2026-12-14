package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/nimling/nimbody/v2/mcp"
	"github.com/nimling/nimbody/v2/state"
	"github.com/spf13/cobra"
)

type Send func(cmd *cobra.Command, method, path string, query url.Values, contentType string, body []byte) ([]byte, error)

func StateCommand(send Send, output *Output) *cobra.Command {
	if output == nil {
		output = &Output{}
	}
	root := &cobra.Command{
		Use:         "state",
		Short:       "The state schema: every group with its create body schema, dependencies, references, filters and field flags",
		Example:     "state",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{AnnotationMCP: mcp.AccessRead},
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := send(cmd, http.MethodGet, PathState, nil, "", nil)
			if err != nil {
				return err
			}
			return output.Print(cmd.OutOrStdout(), cmd.ErrOrStderr(), body)
		},
	}
	root.AddCommand(stateExport(send, output), stateImport(send, output))
	return root
}

func stateExport(send Send, output *Output) *cobra.Command {
	var targets, keys []string
	var store, history, blobs, archive bool
	var file string
	var size int
	var mode string
	cmd := &cobra.Command{
		Use:         "export",
		Short:       "Export records as state lines: a manifest, one line per record and one per blob, or packed into an archive",
		Example:     "state export --target room:location=hq --key room:north --blobs -o rooms.ndjson\nROOMS_STATE_KEY=secret state export --archive -o rooms.tar.zst.age",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{AnnotationMCP: mcp.AccessRead},
		RunE: func(cmd *cobra.Command, args []string) error {
			in := state.ExportRequest{Store: store, History: history, Blobs: blobs}
			for _, raw := range targets {
				target, err := state.ParseTarget(raw)
				if err != nil {
					return Rejected(err.Error(), "")
				}
				in.Targets = append(in.Targets, target)
			}
			for _, raw := range keys {
				group, key, err := state.ParseKey(raw)
				if err != nil {
					return Rejected(err.Error(), "")
				}
				found := false
				for i := range in.Targets {
					if in.Targets[i].Group == group {
						in.Targets[i].Keys = append(in.Targets[i].Keys, key)
						found = true
					}
				}
				if !found {
					in.Targets = append(in.Targets, state.Target{Group: group, Keys: []string{key}})
				}
			}
			payload, err := json.Marshal(in)
			if err != nil {
				return err
			}
			body, err := send(cmd, http.MethodPost, PathState+"/export", nil, "application/json", payload)
			if err != nil {
				return err
			}
			if store {
				return output.Print(cmd.OutOrStdout(), cmd.ErrOrStderr(), body)
			}
			lines := GetStateLines(body)
			read, err := state.Read(bytes.NewReader(lines))
			if err != nil {
				return &Error{Code: ExitFailure, Message: "the export is not state lines", Cause: err}
			}
			switch {
			case archive:
				if file == "" || file == "-" {
					return Rejected("an archive is written to a file", "Pass -o <file>.")
				}
				written, err := statePack(cmd, []state.ArchiveFile{{Name: stateArchiveName, Data: lines}}, file, size, mode, cmd.Flags().Changed("chunk-size"))
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.ErrOrStderr(), stateSummary(read.Manifest, file))
				fmt.Fprintln(cmd.ErrOrStderr(), written)
				return nil
			case file == "" || file == "-":
				if _, err := cmd.OutOrStdout().Write(lines); err != nil {
					return err
				}
			default:
				if err := os.WriteFile(file, lines, 0o600); err != nil {
					return err
				}
			}
			fmt.Fprintln(cmd.ErrOrStderr(), stateSummary(read.Manifest, file))
			return nil
		},
	}
	flags := cmd.Flags()
	flags.BoolVar(&archive, "archive", false, "pack the state lines into one tar archive compressed with zstd, encrypted with age when the key is set in the environment as <CLI>_STATE_KEY, written to the -o file")
	flags.IntVar(&size, "chunk-size", 64, "split an archive over this many MiB into files named <output>.part-0001, <output>.part-0002 and so on; with fastcdc the average size, rounded down to a power of two, and the library's standard sizes when the flag is not given; 0 writes one file")
	flags.StringVar(&mode, "chunk-mode", state.ChunkFixed, "how an archive is split: fixed cuts every --chunk-size MiB, fastcdc cuts on content so data unchanged between two exports lands in the same chunks")
	flags.StringArrayVar(&targets, "target", nil, "group to export, group:field=value,field=value to filter it, repeatable; none exports every group")
	flags.StringArrayVar(&keys, "key", nil, "one record as group:key, repeatable")
	flags.BoolVar(&store, "store", false, "save the export as an asset on the service and print its id")
	flags.BoolVar(&history, "history", false, "include the history of each record")
	flags.BoolVar(&blobs, "blobs", false, "inline the blobs of each record")
	flags.StringVarP(&file, "output", "o", "-", "file to write the state lines to, - for stdout")
	return cmd
}

func stateImport(send Send, output *Output) *cobra.Command {
	var targets, deletes []string
	var mode, asset string
	var dryRun bool
	var chunk int
	cmd := &cobra.Command{
		Use:         "import [file]",
		Short:       "Import state lines, a JSON array, a markdown file, a folder of them, an archive or a stored asset: upsert, create, sync, skip, replace, merge or latest, with deletes by key and a dry run",
		Example:     "state import rooms.ndjson --mode sync --target room:location=hq --dry-run\nstate import docs/changelogs --target changelog --mode upsert\nROOMS_STATE_KEY=secret state import rooms.tar.zst.age",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{AnnotationMCP: mcp.AccessDestructive},
		RunE: func(cmd *cobra.Command, args []string) error {
			in := state.ImportRequest{AssetID: asset, Mode: mode, DryRun: dryRun}
			query := url.Values{}
			if mode != "" {
				query.Set("mode", mode)
			}
			if dryRun {
				query.Set("dry_run", "true")
			}
			for _, raw := range targets {
				target, err := state.ParseTarget(raw)
				if err != nil {
					return Rejected(err.Error(), "")
				}
				in.Targets = append(in.Targets, target)
				query.Add("target", raw)
			}
			for _, raw := range deletes {
				group, key, err := state.ParseKey(raw)
				if err != nil {
					return Rejected(err.Error(), "")
				}
				if in.Delete == nil {
					in.Delete = map[string][]string{}
				}
				in.Delete[group] = append(in.Delete[group], key)
			}
			var wrapped struct {
				Data state.ImportResponse `json:"data"`
			}
			switch {
			case len(args) == 1 && asset != "":
				return Rejected("import takes a file or --asset, not both", "")
			case len(args) == 1:
				inputs, err := stateInputs(cmd, args[0])
				if err != nil {
					return err
				}
				if len(inputs) > 1 && (mode == state.ModeSync || mode == state.ModeReplace) {
					return Rejected(fmt.Sprintf("%s prunes what each request lacks, and %d files are %d requests", mode, len(inputs), len(inputs)), "Use upsert, create, skip, merge or latest, or import one file.")
				}
				for i, input := range inputs {
					request := in
					values := url.Values{}
					for name, list := range query {
						values[name] = list
					}
					if i > 0 {
						request.Delete = nil
					} else {
						for group, keys := range in.Delete {
							for _, key := range keys {
								values.Add("delete", group+":"+key)
							}
						}
					}
					var body []byte
					switch {
					case strings.EqualFold(path.Ext(input.name), ".md"):
						if len(in.Targets) != 1 {
							return Rejected("a markdown file is placed by its group: "+input.name, "Pass --target <group> once.")
						}
						body, err = send(cmd, http.MethodPost, PathState+"/import", values, state.MIMEMarkdown, input.body)
					case chunk > 0 && len(input.body) > chunk<<20 && !bytes.HasPrefix(bytes.TrimLeft(input.body, " \t\r\n"), []byte("[")):
						body, err = stateImportStaged(cmd, send, request, input.body, chunk<<20)
					default:
						body, err = send(cmd, http.MethodPost, PathState+"/import", values, state.MIMENDJSON, input.body)
					}
					if err != nil {
						return err
					}
					var one struct {
						Data state.ImportResponse `json:"data"`
					}
					if err = json.Unmarshal(body, &one); err != nil {
						return &Error{Code: ExitFailure, Message: "the import answer is not json", Cause: err}
					}
					if i == 0 {
						wrapped = one
						if wrapped.Data.Counts == nil {
							wrapped.Data.Counts = map[string]int{}
						}
						continue
					}
					for outcome, count := range one.Data.Counts {
						wrapped.Data.Counts[outcome] += count
					}
					wrapped.Data.Results = append(wrapped.Data.Results, one.Data.Results...)
				}
			case asset != "":
				payload, err := json.Marshal(in)
				if err != nil {
					return err
				}
				body, err := send(cmd, http.MethodPost, PathState+"/import", nil, "application/json", payload)
				if err != nil {
					return err
				}
				if err = json.Unmarshal(body, &wrapped); err != nil {
					return &Error{Code: ExitFailure, Message: "the import answer is not json", Cause: err}
				}
			default:
				return Rejected("import takes a file, a folder, - for stdin, or --asset", "Run '"+cmd.Root().Name()+" state export -o <file>' for a file.")
			}
			if err := output.PrintValue(cmd.OutOrStdout(), wrapped.Data.Results); err != nil {
				return err
			}
			for _, line := range stateGroupCounts(wrapped.Data) {
				fmt.Fprintln(cmd.ErrOrStderr(), line)
			}
			fmt.Fprintln(cmd.ErrOrStderr(), stateCounts(wrapped.Data))
			if refused := wrapped.Data.Counts[state.OutcomeRefused]; refused > 0 {
				return Refused(fmt.Sprintf("%d of %d records refused", refused, len(wrapped.Data.Results)), "Each refused record names its error in the error column.")
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.BoolVar(&dryRun, "dry-run", false, "list every outcome and write nothing")
	flags.StringVar(&mode, "mode", "", "upsert (default), create, sync, which also deletes what the targets reach and the file lacks, skip, which leaves every record that exists as it is, replace, which deletes every record the file lacks in the groups it holds a record of, merge, which writes only the fields the file carries over the existing record, or latest, which keeps whichever of the file and the existing record changed last")
	flags.StringArrayVar(&deletes, "delete", nil, "delete a record as group:key, repeatable")
	flags.StringArrayVar(&targets, "target", nil, "import only this group, group:field=value to narrow what a sync deletes, repeatable; a markdown file takes its group as one --target group")
	flags.StringVar(&asset, "asset", "", "import a stored export by its asset id instead of a file")
	flags.IntVar(&chunk, "chunk", 4, "upload a file over this many MiB in parts of that size to an import session, committed as one import; 0 sends it in one request")
	return cmd
}

func GetStateLines(body []byte) []byte {
	var wrapped struct {
		Data      []json.RawMessage `json:"data"`
		RequestID *string           `json:"request_id"`
	}
	if json.Unmarshal(body, &wrapped) != nil || wrapped.RequestID == nil {
		return body
	}
	var out bytes.Buffer
	for _, line := range wrapped.Data {
		var compact bytes.Buffer
		if json.Compact(&compact, line) != nil {
			out.Write(line)
		} else {
			out.Write(compact.Bytes())
		}
		out.WriteByte('\n')
	}
	return out.Bytes()
}

func stateSummary(manifest state.Manifest, file string) string {
	records, blobs := 0, 0
	for _, group := range manifest.Groups {
		records += group.Count
		blobs += group.Blobs
	}
	target := file
	if target == "" || target == "-" {
		target = "stdout"
	}
	line := fmt.Sprintf("exported %d records in %d groups", records, len(manifest.Groups))
	switch {
	case blobs == 1:
		line += " with 1 blob"
	case blobs > 1:
		line += fmt.Sprintf(" with %d blobs", blobs)
	}
	return line + " to " + target
}

func stateCounts(out state.ImportResponse) string {
	outcomes := make([]string, 0, len(out.Counts))
	for outcome := range out.Counts {
		outcomes = append(outcomes, outcome)
	}
	sort.Strings(outcomes)
	parts := make([]string, 0, len(outcomes))
	for _, outcome := range outcomes {
		parts = append(parts, fmt.Sprintf("%d %s", out.Counts[outcome], outcome))
	}
	line := out.Mode
	if out.DryRun {
		line += " dry run, nothing written"
	}
	if len(parts) == 0 {
		return line + ": nothing to do"
	}
	return line + ": " + strings.Join(parts, ", ")
}

func stateImportStaged(cmd *cobra.Command, send Send, in state.ImportRequest, lines []byte, size int) ([]byte, error) {
	started, err := send(cmd, http.MethodPost, PathState+"/import/session", nil, "application/json", []byte("{}"))
	if err != nil {
		return nil, err
	}
	var session struct {
		Data state.Session `json:"data"`
	}
	if err := json.Unmarshal(started, &session); err != nil || session.Data.ID == "" {
		return nil, &Error{Code: ExitFailure, Message: "the import session answer is not json", Cause: err}
	}
	path := PathState + "/import/session/" + session.Data.ID
	abandon := func(err error) ([]byte, error) {
		_, _ = send(cmd, http.MethodDelete, path, nil, "", nil)
		return nil, err
	}
	parts := stateParts(lines, size)
	for i, part := range parts {
		fmt.Fprintf(cmd.ErrOrStderr(), "upload part %d of %d, %d bytes\n", i+1, len(parts), len(part))
		if _, err := send(cmd, http.MethodPut, path+"/part/"+strconv.Itoa(i+1), nil, state.MIMENDJSON, part); err != nil {
			return abandon(err)
		}
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return abandon(err)
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "commit %d parts\n", len(parts))
	body, err := send(cmd, http.MethodPost, path+"/commit", nil, "application/json", payload)
	if err != nil {
		return abandon(err)
	}
	return body, nil
}

func stateParts(lines []byte, size int) [][]byte {
	parts := make([][]byte, 0)
	var current []byte
	for len(lines) > 0 {
		end := bytes.IndexByte(lines, '\n')
		line := lines
		if end >= 0 {
			line = lines[:end+1]
		}
		lines = lines[len(line):]
		if len(current) > 0 && len(current)+len(line) > size {
			parts = append(parts, current)
			current = nil
		}
		current = append(current, line...)
	}
	if len(current) > 0 {
		parts = append(parts, current)
	}
	return parts
}

func stateGroupCounts(out state.ImportResponse) []string {
	byGroup := map[string]map[string]int{}
	groups := make([]string, 0)
	for _, result := range out.Results {
		if byGroup[result.Group] == nil {
			byGroup[result.Group] = map[string]int{}
			groups = append(groups, result.Group)
		}
		byGroup[result.Group][result.Outcome]++
	}
	lines := make([]string, 0, len(groups))
	for _, group := range groups {
		outcomes := make([]string, 0, len(byGroup[group]))
		for outcome := range byGroup[group] {
			outcomes = append(outcomes, outcome)
		}
		sort.Strings(outcomes)
		parts := make([]string, 0, len(outcomes))
		for _, outcome := range outcomes {
			parts = append(parts, fmt.Sprintf("%d %s", byGroup[group][outcome], outcome))
		}
		lines = append(lines, group+": "+strings.Join(parts, ", "))
	}
	return lines
}

const stateArchiveName = "state.ndjson"

type stateInput struct {
	name string
	body []byte
}

func stateKeyName(cmd *cobra.Command) string {
	return strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(cmd.Root().Name())) + "_STATE_KEY"
}

func stateInputs(cmd *cobra.Command, arg string) ([]stateInput, error) {
	var found []stateInput
	info, err := os.Stat(arg)
	switch {
	case arg == "-":
		body, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return nil, err
		}
		found = []stateInput{{name: arg, body: body}}
	case err == nil && info.IsDir():
		entries, err := os.ReadDir(arg)
		if err != nil {
			return nil, Rejected("cannot read "+arg, "")
		}
		seen := map[string]bool{}
		for _, entry := range entries {
			if !entry.Type().IsRegular() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			full := filepath.Join(arg, entry.Name())
			if base, _, ok := state.ParseChunkName(full); ok {
				if seen[base] {
					continue
				}
				seen[base] = true
				body, err := stateChunks(base)
				if err != nil {
					return nil, err
				}
				found = append(found, stateInput{name: base, body: body})
				continue
			}
			body, err := os.ReadFile(full)
			if err != nil {
				return nil, Rejected("cannot read "+full, "")
			}
			found = append(found, stateInput{name: full, body: body})
		}
		if len(found) == 0 {
			return nil, Rejected(arg+" holds no files", "")
		}
	default:
		base := arg
		if named, _, ok := state.ParseChunkName(arg); ok {
			base = named
		} else if err == nil {
			body, err := os.ReadFile(arg)
			if err != nil {
				return nil, Rejected("cannot read "+arg, "")
			}
			found = []stateInput{{name: arg, body: body}}
		}
		if found == nil {
			body, err := stateChunks(base)
			if err != nil {
				return nil, err
			}
			found = []stateInput{{name: base, body: body}}
		}
	}
	key := os.Getenv(stateKeyName(cmd))
	var out []stateInput
	for _, input := range found {
		if !state.IsArchive(input.body) {
			out = append(out, input)
			continue
		}
		files, err := state.Unpack(input.body, key)
		if errors.Is(err, state.ErrKeyRequired) {
			return nil, Rejected(input.name+": "+err.Error(), "Set "+stateKeyName(cmd)+" to the key it was exported with.")
		}
		if err != nil {
			return nil, Rejected(input.name+": "+err.Error(), "")
		}
		for _, file := range files {
			out = append(out, stateInput{name: file.Name, body: file.Data})
		}
	}
	return out, nil
}

func stateChunks(base string) ([]byte, error) {
	names, _ := filepath.Glob(strings.NewReplacer("*", "[*]", "?", "[?]", "[", "[[]").Replace(base) + state.ChunkSeparator + "*")
	var body []byte
	count := 0
	for _, name := range names {
		if _, _, ok := state.ParseChunkName(name); ok {
			count++
		}
	}
	for number := 1; number <= count; number++ {
		part, err := os.ReadFile(state.GetChunkName(base, number))
		if err != nil {
			return nil, Rejected("the chunk set of "+base+" has no part "+strconv.Itoa(number), "The parts are numbered from 1 without a gap.")
		}
		body = append(body, part...)
	}
	if count == 0 {
		return nil, Rejected("cannot read "+base, "")
	}
	return body, nil
}

func statePack(cmd *cobra.Command, files []state.ArchiveFile, file string, size int, mode string, sized bool) (string, error) {
	key := os.Getenv(stateKeyName(cmd))
	packed, err := state.Pack(files, key)
	if err != nil {
		return "", err
	}
	bytesPerChunk := size << 20
	if mode == state.ChunkFastCDC && !sized {
		bytesPerChunk = -1
	}
	parts, err := state.Split(packed, bytesPerChunk, mode)
	if err != nil {
		return "", Rejected(err.Error(), "")
	}
	if len(parts) == 1 {
		if err := os.WriteFile(file, parts[0], 0o600); err != nil {
			return "", err
		}
	} else {
		for i, part := range parts {
			if err := os.WriteFile(state.GetChunkName(file, i+1), part, 0o600); err != nil {
				return "", err
			}
		}
	}
	line := fmt.Sprintf("archive of %d files, %d bytes", len(files), len(packed))
	if key != "" {
		line += ", encrypted"
	}
	if len(parts) > 1 {
		line += fmt.Sprintf(", in %d chunk files %s", len(parts), state.GetChunkName(file, 1)+" to "+filepath.Base(state.GetChunkName(file, len(parts))))
	}
	return line, nil
}
