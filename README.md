# Home Assistant Sync

A HolyArrs plugin that sends library imports, download failures, and health changes to the Home Assistant event bus as `holyarrs_event`. It can also publish sensor snapshots and sync upcoming releases to a Home Assistant Local Calendar. Home Assistant Sync requires HolyArrs 1.3.27 or newer.

## Install from the HolyArrs catalog (recommended)

1. In HolyArrs, open **Add-ons → Plugins → Home Assistant Sync → Install**. On older versions that show **Plugins** directly, start there. Review and approve the requested access.
2. In the plugin’s **Your choices → Also allow your own server**, approve your Home Assistant hostname. Include the port if it isn’t the default, for example `ha.lan:8123`.
3. In the plugin settings, enter the full **Home Assistant base URL** and save your **Home Assistant access token** in the secret field.
4. Enable **Publish sensor snapshots** for a dashboard, **Forward live events** for event-based automations, or both.

**Catalog installs don’t show a Send a test event button.** If your sensors appear under `sensor.holyarrs_push_` in Home Assistant, no test event is needed for a sensor-only dashboard. To verify live forwarding, review any automations that listen for `holyarrs_event` before enabling **Forward live events**. Then open **Developer Tools → Events** in Home Assistant, listen for `holyarrs_event`, and wait for the next normal library import. Look for `event: library.import` and `test: false`.

For a trusted LAN, a URL such as `http://ha.lan:8123` works with an approved hostname and port. HTTP sends the Home Assistant token and data without encryption. Use HTTPS for remote or untrusted networks.

## Install and test a developer build

1. Extract the archive for your Linux architecture into HolyArrs’ `/config/plugins/_dev/`. The extracted folder must be named `ha-sync`.
2. In HolyArrs, open **Add-ons → Plugins** (or **Plugins** directly on older HolyArrs versions). Choose **Add (+) → Build with code** to enable developer mode, then install **Home Assistant Sync** from the developer folder and approve the requested event access.
3. Approve the destination hostname and configure the base URL and token as above. Keep **Forward live events** off for the first test.
4. With the developer plugin running, listen for `holyarrs_event` in Home Assistant’s **Developer Tools → Events**, then click **Send a test event** in HolyArrs. Verify Home Assistant shows `event: library.import` and `test: true`. HolyArrs logs show whether Home Assistant accepted the request.
5. Enable **Forward live events** when ready. In automations, filter for the event type you want and use `test: false` to exclude test deliveries.

The relay sends the event type, event ID, delivery ID, timestamp, test flag, and a limited payload containing the moment, event kind, and subject. Delivery is best effort. Failed posts are logged and skipped. No Home Assistant add-on is required.

## Move from Home Assistant Event Relay

HolyArrs treats `ha-sync` as a new plugin. Stop the old `ha-event-relay` plugin before enabling sync in `ha-sync`. Re-enter the URL, token, and any calendar or interval settings, then save the owner-host approval for the new plugin. Home Assistant sensor IDs and the `holyarrs_event` event type are shared. You can reuse the same Local Calendar.

## Publish sensor snapshots

In version 0.2.0, reload the plugin and approve the additional HolyArrs read permissions. Turn on **Publish sensor snapshots** in the plugin settings. The first snapshot runs when the plugin starts, then waits for the configured sensor interval before polling again. In **Home Assistant → Developer Tools → States**, filter for `sensor.holyarrs_push_`.

The plugin publishes 14 counts covering library totals, movies, shows, albums, recent and active downloads, health issues, decisions, on-disk items, missing items, items on the way, missing movies, missing TV episodes, and missing albums. Albums counts all included albums for artists currently in the library. Missing Albums counts the subset with at least one missing track. Both count full albums, exclude singles and EPs, and report unavailable if any artist’s album list cannot be read. If a source endpoint fails, the sensors for that group report unavailable. The prefix allows the push sensors to run alongside the existing Monitor add-on during comparison. Download counts cover downloads managed by HolyArrs. The Monitor add-on can also include outside torrents visible to its account.

## Sync upcoming releases to a Local Calendar

Version 0.3.0 adds an optional calendar sync. Create a dedicated **Local Calendar** in Home Assistant under **Settings → Devices & services → Add integration**. Copy the calendar entity ID from **Developer Tools → States**.

Reload the relay and approve **Calendar read**. In the relay's settings, enter the entity ID in **Home Assistant Local Calendar entity ID**. The relay runs a sync at startup and again after the configured calendar interval. It reads a 30-day window from HolyArrs and sends individual events to Home Assistant. It updates matching events and removes future events that it previously created when they disappear from that window. Events without the relay's marker are ignored. An empty calendar entity setting disables sync.

The Home Assistant endpoint must allow WebSocket connections at `/api/websocket`. Check HolyArrs logs for **Home Assistant calendar synced** or **Home Assistant calendar is current**. The second sync should report that the calendar is current when the source schedule hasn't changed.

Build from the relay directory using `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o plugin .`. Use `GOARCH=arm64` for ARM64 or `GOARCH=arm GOARM=7` for 32-bit ARMv7.


## Sync intervals

Set **Sensor sync interval (seconds)** to 15–86400 seconds (default 60) and **Calendar sync interval (seconds)** to 60–86400 seconds (default 300). Both syncs run at startup when enabled. Each interval starts after the previous pass completes. Blank or out-of-range values use the default. Live events are forwarded as they occur.
