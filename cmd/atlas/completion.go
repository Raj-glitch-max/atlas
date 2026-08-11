package main

import (
	"fmt"
	"io"
)

var cliCommands = []string{
	"delegate", "issue", "verify", "bundle", "inspect",
	"revoke", "delegations", "ls", "graph", "audit",
	"stats", "doctor", "version", "completion", "help",
}

func cmdCompletion(out io.Writer, _ *client, args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(out, "usage: atlas completion <bash|zsh|fish|powershell>")
		return exitUsage
	}
	switch args[0] {
	case "bash":
		fmt.Fprint(out, bashCompletion())
	case "zsh":
		fmt.Fprint(out, zshCompletion())
	case "fish":
		fmt.Fprint(out, fishCompletion())
	case "powershell", "pwsh":
		fmt.Fprint(out, powershellCompletion())
	default:
		fmt.Fprintf(out, "completion: unsupported shell %q (expected bash, zsh, fish, or powershell)\n", args[0])
		return exitUsage
	}
	return exitOK
}

func bashCompletion() string {
	return `_atlas_completions() {
  local cur="${COMP_WORDS[COMP_CWORD]}"
  local cmds="delegate issue verify bundle inspect revoke delegations graph audit stats doctor version completion help"
  if [ "$COMP_CWORD" -eq 1 ]; then
    COMPREPLY=( $(compgen -W "$cmds" -- "$cur") )
    return 0
  fi
}
complete -F _atlas_completions atlas
`
}

func zshCompletion() string {
	return `#compdef atlas
_atlas() {
  local -a commands
  commands=(
    'delegate:grant a scoped, expiring, revocable capability'
    'issue:alias for delegate'
    'verify:verify a capability (online or --offline)'
    'bundle:export trust bundle for offline verification'
    'inspect:decode capability claims locally'
    'revoke:revoke a capability by instance id'
    'delegations:list issued capabilities'
    'graph:show the delegation graph'
    'audit:show recent audit events'
    'stats:show server counters and snapshot age'
    'doctor:check server reachability or offline bundle health'
    'version:show client and server versions'
    'completion:generate shell completion script'
  )
  _describe 'command' commands
}
_atlas "$@"
`
}

func fishCompletion() string {
	return `complete -c atlas -f
complete -c atlas -n "__fish_use_subcommand" -a "delegate issue verify bundle inspect revoke delegations graph audit stats doctor version completion help"
`
}

func powershellCompletion() string {
	return `Register-ArgumentCompleter -Native -CommandName atlas -ScriptBlock {
  param($wordToComplete, $commandAst, $cursorPosition)
  $cmds = @('delegate','issue','verify','bundle','inspect','revoke','delegations','graph','audit','stats','doctor','version','completion','help')
  $cmds | Where-Object { $_ -like "$wordToComplete*" } | ForEach-Object {
    [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)
  }
}
`
}
