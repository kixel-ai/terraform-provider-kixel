# m1: Post-`v0.1.0` token provisioning and atomic auth endpoint writes

## Goal

Expand the published provider toward `VISION.md`'s zero-dashboard topology once
`v0.1.0` ships: migrate `kixel_auth_endpoint` to atomic `POST`/`PATCH` when
upstream `moq-dev/moq.pro#7938` deploys, and add least-privilege project and
organization API token management (`kixel_project_token`, `kixel_org_token`,
`data.kixel_org`). Media/AI compute pipeline resources (`transcode`,
`transcribe`, `dubbing`, `voice`, `container`) wait for `moq-dev/moq.pro`'s
`quest/m2/pipelines-spike.md` to settle `/v1` route shapes before scoping.
