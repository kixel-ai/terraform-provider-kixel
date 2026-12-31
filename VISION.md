# Vision

Kill click-ops for live media and real-time AI—completely, and ship fast.

Live video, audio, and voice-AI platforms are stuck in web consoles—almost nobody outside Cloudflare ships Terraform. Real-time media should be as boring to provision as DNS: one `tofu apply` or `terraform apply`, written by a human or cold-start agent, stands up `dev`/`staging`/`prod` beside your buckets, DNS, and secrets with zero dashboard clicks.

## North star

- **Full org-to-project topology, zero dashboard.** Own every static Kixel resource in `kixel-ai/kixel`: orgs, RBAC/members, billing settings, org/project API tokens, projects, public access, session limits, auth endpoints, signing keys, stream keys, webhooks, recording rules, and standing media/AI transforms (transcode, transcribe, dubbing, voice AI). Payment cards stay in the browser; any other static click-ops or Terraform-hostile `/v1` shape is an upstream `/v1` bug to fix immediately—co-evolve `/v1` and this provider instead of waiting passively for freezes.
- **Agent-first HCL, proven mechanically.** Cold-start LLMs write valid HCL on the first try and get a clean second `plan`: minimal schemas, split singletons, no volatile or caller-dependent state, actionable errors naming the exact grant or fix, machine-readable schema docs (`llms.txt` + `tfplugindocs`), and applied-example empty-second-plan tests on Terraform and OpenTofu.
- **Zero-downtime & small blast radius.** Every secret rotates in place or with overlap, credentials stay write-only, unsafe state transitions fail closed at `plan`, and release/publish pipelines are mechanically gated on full verification.
- **OpenAPI-compiled wire, proved end-to-end.** Hand-written HCL over OpenAPI 3.1-generated wire bindings—zero local spec patches or unverified mocks. Push verification as far as possible: fuzzing and property tests on every parser/normalizer, seeded fault-injected lifecycle simulations proving idempotence and rotation invariants, live staging acceptance across Terraform and OpenTofu for every project-scoped resource under the least-privilege `acceptance` token, and isolated CI-only staging acceptance for org- and token-scoped resources under `acceptance-org`.
- **Ruthless pruning & bold rewrites.** Ship the cleanest long-term schema and internals as fast as possible. Delete temporary upstream workarounds, legacy crutches, and weak generator/test layers outright instead of bolting onto them.
- **Multiply from Protocol 6.** Keep one lean Go Protocol 6 provider as the canonical engine; once shipping, mechanically bridge to other IaC ecosystems (Pulumi, CDKTF, Crossplane) rather than maintaining hand-written forks.

## Anti-goals

- **No runtime/ephemeral state in `tfstate`.** Terraform owns static topology, credentials, and ceilings—never active broadcasts, media JWTs, on-demand triggers, usage metrics, or recording-asset browsing (those belong in the Kixel CLI, MCP, and MoQ).
- **No legacy shims or speculative abstractions.** No pre-1.0 compatibility aliases, dual attributes, or generic CRUD frameworks—and never build provider-side hacks to paper over fixable `/v1` defects.
- **No separate hand-maintained IaC providers.** Bridge from this Protocol 6 provider instead of duplicating schemas across tools.
