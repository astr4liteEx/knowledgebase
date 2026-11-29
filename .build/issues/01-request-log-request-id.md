# 01 — Request log lines have an empty request ID

Type: bug
Status: todo
Found in: 08

`Server.New` wraps the mux as `logRequests(requestIDs(...))`. `requestIDs`
puts the ID in the inner request's context, so `logRequests` reads an empty
ID from the outer request: every `msg=request` line logs `request_id=""`.
The `X-Request-ID` response header and error bodies are correct. Seen in the
step 08 smoke test's serve log. Fix by generating the ID before logging (swap
the two middlewares, or have `requestIDs` record the ID in `requestInfo`), and
assert the logged ID equals the header in `TestNoTokenInLogs`.

## Comments
