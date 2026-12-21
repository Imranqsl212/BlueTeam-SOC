# Blue SOC Lite

Use a new private directory. In the owner review tree, open `public/` on Apple Silicon and run `./packages/darwin-arm64/bluesoc serve -port 0`. For a source checkout follow the README. In a standalone Lite archive with a `bin/` directory, use the following command from its extracted root.

```sh
bin/bluesoc serve -port 0
```

Open the printed **127.0.0.1** URL. Press Ctrl+C in the terminal to stop. Use a fixed port such as 8123 to reuse the browser's workspace selection. The database is in `.data/lite.db`. An interrupted session can be reopened with the same command.

The default mode trusts users and processes on this computer. Use a single private account and synthetic data for this evaluation build. Never expose the port through a proxy. The archive is unsigned. Compare the digest against a separately trusted copy before use.

Select a timeline event, then **Raw**. Review the process tree and findings. Choose **Compare rules**, inspect removed and retained events, then **Save regression**. Review the export before downloading. Import the JSON bundle into a fresh workspace and choose **Tests** to run it.

The optional `soc-observe` command needs explicit arguments to take a single sample of its own runtime. The app does not invoke it. No model or cloud service is required. The source distribution contains the full documentation, synthetic fixtures and optional Python tools.

## Optional profiles

For the optional question selector, start a trusted local Ollama service with the installed tag `qwen2.5-coder:1.5b`. When the service listens on port 18434, run this command.

```sh
bin/bluesoc serve -ollama http://127.0.0.1:18434 -model qwen2.5-coder:1.5b -model-workspace demo-third-export
```

Open **Review → Ask about this case** to inspect the category preview and choose **Ask local model**. Only a fixed question key and category choices vary in the prompt. The application validates the selected index before showing any cited evidence. Use **Ask locally** for the built-in checks. No weights or inference server are included.

The same binary supports an experimental, loopback-only Team profile. It requires a separate private PostgreSQL cluster, an access policy and dedicated SQLite evidence. Use the source checkout's `docs/team.md` and `make team` for the setup, shutdown and paired recovery tools. Do not mix databases or expose the service to other machines.
