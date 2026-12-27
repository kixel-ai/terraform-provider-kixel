# Vision

Kill click-ops for live media and real-time AI.

Live video, audio, and voice-AI platforms are still stuck in web consoles—almost nobody outside Cloudflare ships Terraform. Real-time media should be as boring to provision as DNS: one `tofu apply` or `terraform apply`, written by a human or cold-start agent, stands up `dev`/`staging`/`prod` beside your buckets, DNS, and secrets with zero dashboard clicks.

## North star

- **Zero-dashboard topology.** Long-lived Kixel config—projects, access, signing keys, BYOB buckets, webhooks, standing media/AI rules (recording, transcode, transcribe, dubbing, voice AI), and on-demand ceilings—lives in `kixel-ai/kixel`. If static config needs a browser click, fix `/v1` upstream.
- **Agent-first HCL.** Cold-start LLMs should write valid HCL on the first try and get a clean second `plan`: minimal schemas, split singletons, no volatile or caller-dependent state, and errors naming the exact grant or fix.
- **Zero-downtime rotation.** Every secret rotates in place or with overlap—never destructive replacement of live endpoints.
- **OpenTofu and Terraform as equals.** One small Go Protocol 6 provider verified against live staging on both tools: hand-written HCL anchored to `/v1`'s `api.json`, not mock guesswork.

## Anti-goals

- **Not a 1:1 `/v1` mirror.** Terraform owns static topology and policy ceilings, not runtime ops. Ephemeral broadcasts, media JWTs, on-demand triggers, and billing/asset browsing belong in the Kixel CLI, MCP, and MoQ—not `tfstate`.
- **Don't chase unsettled `/v1` drafts.** Ship a lean, dogfooded `v0.1.0` on frozen `/v1` contracts first.
- **No over-hardening.** Skip pre-1.0 migration shims, speculative dual attributes, generic CRUD/mock frameworks, and custom doc/lint tooling (`tfplugindocs` + `terraform validate` suffice). Validate only plan/apply drift traps; let `/v1` own policy and extensible enums.
- **No IaC sprawl.** No separate Pulumi, CDKTF, or Crossplane providers unless real demand justifies bridging this one.
