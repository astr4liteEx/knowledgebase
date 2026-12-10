Output docs/demo/admin.gif
Set Width 1200
Set Height 720
Source docs/demo/common.tape

Hide
Type "source /tmp/knowledgebase-demo/admin.env; cd /tmp/knowledgebase-demo/work; clear"
Enter
Show

Type "knowledgebase change get --review"
Sleep 300ms
Enter
Sleep 2.5s
Type "knowledgebase change approve $(cat /tmp/knowledgebase-demo/proposal.id) --note 'clearer'"
Sleep 300ms
Enter
Sleep 2.5s
Type "knowledgebase sync && knowledgebase entry get git-branch-show"
Sleep 300ms
Enter
Sleep 3s
Hide
