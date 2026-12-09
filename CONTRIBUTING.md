# Contributing

Pull requests are welcome. To report a bug or request a feature, open an issue, use **Report a bug** or **Request a
feature** in dbSelect's menu, or write to [dbselect.app/support](https://dbselect.app/support). Report a vulnerability
privately, as [`SECURITY.md`](SECURITY.md) says.

## The Contributor License Agreement

dbSelect's source is offered under the PolyForm licenses and also sold under the Hypoxia Commercial License, so
Hypoxia needs the right to license what you contribute under both. Before your first pull request is merged, sign the
[Hypoxia Contributor License Agreement 1.0.0](CLA.md) through
[CLA Assistant](https://cla-assistant.io/MicahParks/dbselect), which also asks in the pull request; you sign with your
GitHub account.

- You keep the copyright in your work.
- One signature covers every contribution to every Hypoxia project.
- If your employer has rights in your work, get its permission before you sign.

## Pull requests

- One change per pull request, saying what it changes and why.
- Run `just test` and `just lint`, and `just e2e` for a change to a screen
  ([`DEVELOPMENT.md`](DEVELOPMENT.md#testing)). Building the web UI needs your own Font Awesome Pro and Web Awesome Pro
  subscriptions ([`DEVELOPMENT.md`](DEVELOPMENT.md#requirements)).
- A change to what dbSelect does updates its page under [`docs/`](docs/index.mdx) in the same pull request.
- Never commit a file of Font Awesome Pro or Web Awesome Pro, the built web UI (`internal/webui/dist/`), or a binary.
