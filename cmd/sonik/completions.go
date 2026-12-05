package main

import (
	"fmt"
	"io"
	"strings"

	serrors "github.com/Irithell/sonik/internal/errors"
)

// completionCommands are the subcommands offered after "sonik". Flag names are not listed
// here: the scripts read them from "sonik <command> -h", so they never drift from the code.
var completionCommands = []string{
	"analyze", "calibrate", "compare", "completions", "doctor", "export", "help",
	"import", "list", "register", "remove", "update", "version", "worker",
}

const bashCompletion = `# bash completion for sonik: source <(sonik completions bash)
_sonik() {
    local cur=${COMP_WORDS[COMP_CWORD]}
    if [[ $COMP_CWORD -eq 1 ]]; then
        COMPREPLY=($(compgen -W "%[1]s" -- "$cur"))
    elif [[ ${COMP_WORDS[1]} == completions ]]; then
        COMPREPLY=($(compgen -W "bash zsh fish" -- "$cur"))
    elif [[ $cur == -* ]]; then
        COMPREPLY=($(compgen -W "$(sonik "${COMP_WORDS[1]}" -h 2>/dev/null | sed -n 's/^  -\([^ ]*\).*/--\1/p')" -- "$cur"))
    else
        COMPREPLY=($(compgen -f -- "$cur"))
    fi
}
complete -o filenames -o bashdefault -F _sonik sonik
`

const zshCompletion = `#compdef sonik
# zsh completion for sonik: source <(sonik completions zsh), or save as _sonik in $fpath
_sonik() {
    if (( CURRENT == 2 )); then
        compadd -- %[1]s
    elif [[ $words[2] == completions ]]; then
        compadd -- bash zsh fish
    elif [[ $PREFIX == -* ]]; then
        local -a flags
        flags=(${(f)"$(sonik $words[2] -h 2>/dev/null | sed -n 's/^  -\([^ ]*\).*/--\1/p')"})
        compadd -- $flags
    else
        _files
    fi
}
if [[ $funcstack[1] == _sonik ]]; then
    _sonik "$@"
else
    compdef _sonik sonik
fi
`

const fishCompletion = `# fish completion for sonik: sonik completions fish | source
function __sonik_flags
    set -l cmd (commandline -opc)[2]
    sonik $cmd -h 2>/dev/null | string replace -rf -- '^  -(\S+).*' '--$1'
end
complete -c sonik -n __fish_use_subcommand -f -a "%[1]s"
complete -c sonik -n '__fish_seen_subcommand_from completions' -f -a "bash zsh fish"
complete -c sonik -n 'not __fish_use_subcommand; and string match -q -- "-*" (commandline -ct)' -f -a '(__sonik_flags)'
`

func runCompletions(args []string, out io.Writer) error {
	scripts := map[string]string{"bash": bashCompletion, "zsh": zshCompletion, "fish": fishCompletion}
	if len(args) != 1 || scripts[args[0]] == "" {
		return serrors.New(serrors.CodeInvalidRequest, "usage: sonik completions bash|zsh|fish")
	}
	_, err := fmt.Fprintf(out, scripts[args[0]], strings.Join(completionCommands, " "))
	return err
}
