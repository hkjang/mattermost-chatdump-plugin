# Mattermost Chatdump Plugin

Mattermost plugin for exporting recent chat history on demand.

## Features

- Channel header button for downloading recent history
- Supports direct messages, public channels, and private channels
- Export formats: `txt`, `json`, `csv`
- Range limited to recent `N` weeks
- Server streams the file directly and does not keep an export copy after download

## Access rules

- Direct messages: only a participant in the DM can export it
- Channels: only a current channel member can export it
- Group messages and other unsupported channel types are blocked

## Admin settings

- Enable or disable chat export
- Maximum export range in weeks
- Default export range in weeks
- Allowed formats
- Default format

## Local development

```bash
make dist
```

The bundle is created at:

```bash
dist/com.hkjang.mattermost-chatdump-plugin-<version>.tar.gz
```

## Release

- Push a tag like `v0.5.1`
- GitHub Actions builds the plugin on Linux
- The workflow publishes the generated `.tar.gz` to the GitHub release

The release workflow builds on Linux and explicitly preserves executable permissions on server binaries to avoid plugin deployment permission errors.
