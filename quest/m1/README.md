# m1: Zero-dashboard topology expansion and atomic auth endpoint writes

## Goal

Expand the provider toward `VISION.md`'s full zero-dashboard org-to-project
topology (decoupled from `v0.1.0` publish): add least-privilege project and
organization API tokens (`kixel_project_token`, `kixel_org_token`,
`data.kixel_org`) once `moq-dev/moq.pro#7997` deploys, and switch
`kixel_auth_endpoint` to atomic `POST`/`PATCH` once merged
`moq-dev/moq.pro#8035` deploys. Media/AI compute transform resources
(`transcode`, `transcribe`, `dubbing`, `voice`, `container`) follow once
`/v1/projects/{pid}/transforms` (`moq-dev/moq.pro#8046`) ships.
