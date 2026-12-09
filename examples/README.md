# Example Configurations

These files demonstrate supported podsync configuration patterns. They are
examples for documentation and testing, not recommendations or endorsements
of the listed podcasts and news sources.

- `podcasts.toml` shows ordinary podcast sources with artist metadata, bounded
  queues, ordering, unplayed-only selection, an unlimited archive feed, and a
  global Trash playlist with a configurable title and limit.
- `daily-briefing.toml` shows several sources partitioned into logical feeds
  with artist metadata, filtering, and one ordered briefing.

Validate either file without changing a device:

```bash
podsync validate-config --config examples/podcasts.toml
podsync validate-config --config examples/daily-briefing.toml
```

After customizing and reviewing an example, install it explicitly onto a mounted
device:

```bash
podsync config install --device-root /media/ipod --config examples/podcasts.toml
```

The DLF Presseschau source combines multiple editions. The example uses the
generic `title_contains = "Zeitungen"` filter to create a logical feed for the
newspaper editions. This depends on the current published title wording and
should be reviewed if DLF changes those titles.

The configuration format does not fetch feeds during validation. Refreshing a
configured device performs the network requests and stores the resulting feed
and episode state on the device.
