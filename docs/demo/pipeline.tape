Output docs/demo/pipeline.gif
Set Width 1280
Set Height 760
Source docs/demo/common.tape

Hide
Type "source /tmp/kb-demo/admin.env; cd /tmp/kb-demo/work; clear"
Enter
Show

Type "head -n 3 nessus-results.jsonl"
Sleep 300ms
Enter
Sleep 2s
Type "kb match --key nessus.plugin_id --type report-finding --emit finding --dedupe nessus-results.jsonl | jq -c '{title, severity, targets}'"
Sleep 300ms
Enter
Sleep 4s
Hide
