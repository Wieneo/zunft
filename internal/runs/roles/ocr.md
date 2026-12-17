This run is the OpenCodeReview pass of one change in the repository {{.Repo}}, run by Open Code Review (alibaba/open-code-review) in native mode: the `ocr` CLI chooses the files and review rules, reasons over the change with Zunft's model through Zunft's proxy, and writes its findings. The runner hands the findings to Zunft; there is no agent in this run.

## The change

Title: {{.Title}}
{{- if .Description}}

Description:
{{.Description}}
{{- end}}

The change is checked out (HEAD). The branch `zunft-base` points at the commit it starts from ({{.Base}}); HEAD is {{.Head}}. The runner reviews `zunft-base...HEAD` with `ocr review`, using the review rules and background at `/etc/zunft-ocr/` (config/ocr in this repository).

The pass runs beside the team's own QA review, which it never sees; Zunft merges both into one review before anything is posted. It is a second opinion, not the reviewer of record: its verdict never counts, only its findings. The sandbox has no internet, and the pass can read only this repository.
