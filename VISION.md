# Vision

Kill click-ops for live media and real-time AI.

Live video, audio, and voice-AI platforms are stuck in web consoles—almost nobody outside Cloudflare ships Terraform. Real-time media should be as boring to provision as DNS: one `tofu apply` or `terraform apply`, written by a human or cold-start agent, stands up `dev`/`staging`/`prod` beside your buckets, DNS, and secrets with zero dashboard clicks.

## North star

- **Org-to-project topology, zero dashboard.** Ship a tight project-scoped `v0.1.0` on frozen `/v1` contracts (projects, access, auth, signing keys, BYOB buckets, recording rules, webhooks), then add settled media/AI rules (transcode, transcribe, dubbing, voice AI), on-demand ceilings, app tokens, and org RBAC/CI tokens. Payment cards stay in the browser; any other static click-ops is a `/v1` bug to fix upstream.
- **Agent-first HCL.** Cold-start LLMs write valid HCL on the first try and get a clean second `plan`: minimal schemas, split singletons, no volatile or caller-dependent state, and errors naming the exact grant or fix.
- **Zero-downtime rotation.** Every secret rotates in place or with overlap—never destructive replacement of live endpoints.
- **Hand-written HCL, OpenAPI-generated wire.** One small Go Protocol 6 provider verified against live staging on OpenTofu and Terraform: hand-written HCL over `api.json`-generated client types, not mock guesswork.

## Anti-goals

- **Not a 1:1 `/v1` mirror.** Terraform owns static topology, credentials, and ceilings—drop `usage`/`recordings` data sources and leave ephemeral broadcasts, media JWTs, and on-demand triggers to the CLI, MCP, and MoQ. Defer stream keys until post-`v0.1.0` demand proves them.
- **No chasing `/v1` drafts.** Wait for endpoints to freeze and dogfood `v0.1.0` first.
- **No over-hardening.** Skip pre-1.0 migration shims, speculative dual attributes, CRUD/mock frameworks, and custom `llms.txt`/AST tooling (`tfplugindocs` + `terraform validate` suffice). Validate only drift traps; let `/v1` own policy and enums.
- **No IaC sprawl.** No Pulumi, CDKTF, or Crossplane providers unless real demand justifies bridging this one.
