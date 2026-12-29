# m1: Zero-dashboard topology expansion and atomic auth endpoint writes

## Goal

Expand the provider toward `VISION.md`'s full zero-dashboard org-to-project
topology (decoupled from `v0.1.0` publish): add `kixel_stream_key`,
`kixel_org_billing_settings`, least-privilege project and organization API
tokens (`kixel_project_token`, `kixel_org_token`, `data.kixel_org`), and switch
`kixel_auth_endpoint` to atomic `POST`/`PATCH` when `moq-dev/moq.pro#7938`
deploys. Media/AI compute pipeline resources (`transcode`, `transcribe`,
`dubbing`, `voice`, `container`) co-evolve as `moq-dev/moq.pro`'s
`quest/m2/pipelines-spike.md` settles the `/v1` route shape.
