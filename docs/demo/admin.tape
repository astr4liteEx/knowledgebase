Output docs/demo/admin.gif
Set Width 1200
Set Height 720
Source docs/demo/common.tape

Hide
Type "source /tmp/kb-demo/admin.env; cd /tmp/kb-demo/work; clear"
Enter
Show

Type "kb change get --review"
Sleep 300ms
Enter
Sleep 2.5s
Type "kb change approve $(cat /tmp/kb-demo/proposal.id) --note 'clearer'"
Sleep 300ms
Enter
Sleep 2.5s
Type "kb sync && kb entry get git-branch-show"
Sleep 300ms
Enter
Sleep 3s
Hide
