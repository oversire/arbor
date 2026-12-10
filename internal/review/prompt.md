Review notes for branch {{.Branch}}.
{{range .Worktrees}}- {{.Label}} (base {{.Base}})
{{end}}
Fix each note below. Do not change other code. Run the tests when you are done. If a note is a question, answer it before you change code.
{{range .Worktrees}}{{range .Files}}
## {{.Label}}
{{range .Notes}}- {{if .Symbol}}Function {{.Symbol}}{{if .Line}} (line {{.Line}}){{end}}{{else if gt .EndLine .Line}}Lines {{.Line}} to {{.EndLine}}{{else if .Line}}Line {{.Line}}{{else}}Note{{end}} [{{.Kind}}]{{if .Outdated}} (outdated){{end}}: {{.Text}}
{{if .Code}}  `{{.Code}}`
{{end}}{{end}}{{end}}{{end}}
