use std::ffi::OsString;

use clap_complete::{Shell, generate};

use crate::command::{Command, Operands, Text, completed};
use crate::outcome::{Answer, Failure};
use crate::session::Session;

const POWERSHELL_WORD: &str = "$element = $commandElements[$i]";
const POWERSHELL_FLAGS: &str = "
            if ($element.Value -in '--repo', '--home') { $i++; continue }
            if ($element.Value -match '^--(repo|home|json|no-color)(=|$)') { continue }";

#[derive(clap::Args)]
pub struct Completion {}

impl Command for Completion {
    const USAGE: &'static str = "completion <bash|zsh|fish|powershell>";
    const ABOUT: &'static str = "Print the script that lets a shell complete aqt-rig with Tab";
    const DETAILS: &'static str = "Print the script that lets a shell complete aqt-rig with Tab

Add the line for your shell to the file it reads when it starts:
  bash        ~/.bashrc                   eval \"$(aqt-rig completion bash)\"
  zsh         ~/.zshrc, after compinit    source <(aqt-rig completion zsh)
  fish        ~/.config/fish/config.fish  aqt-rig completion fish | source
  powershell  $PROFILE                    aqt-rig completion powershell | Out-String | Invoke-Expression";
    const EXAMPLES: &'static str = "aqt-rig completion zsh";
    const OPERANDS: Operands = Operands::OneOf(&["bash", "zsh", "fish", "powershell"]);

    fn run(self, operands: Vec<OsString>, _: &mut Session<'_>) -> Answer {
        let named = operands.first().and_then(|shell| shell.to_str()).unwrap_or_default();
        let shell: Shell = named.parse().map_err(|error: String| Failure::usage(error))?;
        let mut script = Vec::new();
        generate(shell, &mut completed(), "aqt-rig", &mut script);
        // clap_complete 4.6 spells a program name with a dash in two ways for bash, which then finds no
        // command below it.
        let script = String::from_utf8_lossy(&script).replace("aqt__subcmd__rig", "aqt__rig");
        // It also reads a file name it found as a pattern, which can name another file. Without a reply bash
        // completes file names itself.
        let script = script.replace(r#"($(compgen -f "${cur}"))"#, "()");
        // Its PowerShell script stops at the first flag, so it would miss a command after `--repo <folder>`.
        let script = script.replace(POWERSHELL_WORD, &[POWERSHELL_WORD, POWERSHELL_FLAGS].concat());
        Ok(Box::new(Text(script)))
    }
}
