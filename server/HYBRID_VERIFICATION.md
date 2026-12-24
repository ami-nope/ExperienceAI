# Hybrid execution verification

## Local checks on 24 December 2026

| Check | Result |
| --- | --- |
| `go test -count=1 -json ./...` | Passed 154 top-level tests |
| `go test -race -count=1 ./...` | Passed |
| `go vet ./...` | Passed |
| `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bridge .` | Passed, 9,207,968 bytes |
| `dotnet build ExperienceAI -c Release` | Passed, zero warnings and errors |
| `dotnet test ExperienceAI.Tests -c Release` | Passed 110 tests with zero skips |

The running Windows application locked the usual Release executable. The successful .NET checks used `--no-restore` and `-p:BaseOutputPath` pointing to a separate temporary output directory. The running application was left in place. The Linux binary was built in a temporary directory and was not deployed.

## Investigation of repeated accessibility requests in cb95a9e

The Responses loop returned refreshed inventories to the planner after successful actions. It could request the same inventory again while seeking completion evidence. Mixed mode also lacked the initial semantic inventory, and the named sequence parser missed phrasing such as “select”. These paths could spend the budget before executing or reporting the result.

Luna Decisions was optional and disabled by default. The previous code invoked it for specific ambiguity, bounded verification and recovery cases. A successful semantic sequence did not itself trigger a Decisions request. The historical deployment settings and request logs were unavailable, so the exact reason for the live run cannot be confirmed.

Deploy both the Windows client and bridge for scoped final UIA readback. Check the dashboard for the decision reason and request count, deduplicated inventories, action execution, final verification, completion overhead and total elapsed time. A unique readable result can complete with zero Decisions requests. Missing or contradictory evidence must leave the task unverified.

## Simulated integration results

The Go tests use HTTP fixtures and a Windows command executor double. Synthetic JPEGs and scripted model replies exercise the orchestration. They do not measure model vision accuracy or real pointer dispatch.

* The 41-element accessibility fixture executed Clear, Four, Multiply, Six and Equals. The explicit sequence used zero inference requests and the mixed task used one planning request. Both returned the observed “Display is 24” without a summary turn or screenshots. A separate fixture selected among ambiguous results with one text-only Decisions request. A non-Calculator fixture read an export status.

* The explicit five-button task performed Clear, Eight, Multiply, Seven and Equals once each. The fixture returned 56 on a separate final read. The run captured six frames and transmitted two. It used two Responses requests and 1,800 fixture input tokens under the unchanged 15,000 input-token ceiling.
* The escalation case returned an incorrect initial read. Terra reread the same final frame. Three requests and five clicks were recorded. A wrong result with escalation disabled stopped the task.
* The semantic procedure used refreshed observation IDs, no screenshots and no inference. The restart case reloaded a pending template and required another complete execution.
* A saved window-list and focus procedure could not answer a live screenshot query. The reader received one fresh frame.
* Other tests exercise disabled controls, missing dependencies, negative restrictions, changed frames, invalid Decisions choices, low confidence, cancellation, local authorization loss, and verification budget limits. The browser replay fixture now explicitly describes an enabled candidate to match the Windows contract.

## Live evaluation outstanding

No live AICredits key was available to this run. No paid gateway call, real Calculator click benchmark, or multimodal Decisions request was made. Screenshot Decisions remains disabled. The supplied latency and cost observations are historical inputs. A reduction of at least 50 percent in inference requests, token savings, and an elapsed time below five seconds remain live evaluation goals. Compare equivalent tasks and account pricing using the dashboard on an authorized Windows deployment.
