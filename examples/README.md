# Example Configuration

`daily-briefing.toml` is a distinct, populated example showing several sources,
logical feeds, a filtered partition, and an ordered briefing. It also supplies
the opt-in live RSS test. Its podcast URLs are examples, not recommendations or
subscriptions to install automatically.

The comprehensive, self-documenting configuration references are
[`configs/device.template.toml`](../configs/device.template.toml) and
[`configs/host.template.toml`](../configs/host.template.toml). Release archives
include both templates. Copy a template to a working file, edit it with a text
editor, validate it, and explicitly install it:

```bash
podsync validate-device-config --config ./my-device.toml
podsync install-device-config --device-root /media/device --config ./my-device.toml
```

Validation does not fetch feeds. Installing the device configuration reconciles
newly configured sources into the device database; it does not delete catalog
records for sources removed from the TOML file.

To exercise the live-feed workflow, set `PODSYNC_REAL_FEEDS=1` when running the
CLI integration test suite. Normal tests validate this example without network
access.
