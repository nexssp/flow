package cli

func init() {
	helpRegistry["fmt"] = helpText{
		Summary: "Format .nflow source without running it. Named files resolve and cache external @require bundles; use `nflow lint` for full compiler validation.",
		Usage:   "nflow fmt [--write | --check] [--stdin] [--migrate] [--source-root DIR] [FILE ...]",
		Flags: `      --write   atomically rewrite named files
      --check   exit non-zero if named files need formatting
      --stdin   read source from stdin and write formatted source to stdout
      --migrate  rewrite legacy @end blocks to braced form (@pipeline name { ... }); opaque @go action blocks keep @end; combine with --write to rewrite files, --check to fail while legacy blocks remain
      --source-root DIR  confine filesystem @include paths to this directory
      -         read stdin when used as the single input`,
		Examples: []string{
			`nflow fmt flows/client.nflow > formatted.nflow`,
			`nflow fmt --write flows/client.nflow`,
			`nflow fmt --check flows/*.nflow`,
			`nflow fmt --migrate --write flows/legacy.nflow`,
			`nflow fmt --check --source-root . tests/fixtures/nflows/runtime.nflow`,
			`printf 'source->action\n' | nflow fmt --stdin`,
		},
	}
}
