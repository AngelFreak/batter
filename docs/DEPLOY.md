# Deploying Batter

A step-by-step guide for putting Batter on a server ("the box") with Android
phones wired to it: over USB, or on a wired phone network (section 7). No
configuration file is needed for a standard install.

## 1. What you need

- A Linux machine with free USB ports (or a powered USB hub) for the phones.
- [Docker](https://docs.docker.com/engine/install/) with the Compose plugin
  (`docker compose version` should print a version).
- Android phones with **USB debugging** enabled:
  1. **Settings → About phone** → tap **Build number** 7 times.
  2. **Settings → System → Developer options** → turn on **USB debugging**.
- Free TCP ports 80 and 443 for Caddy and UDP 8189 for WebRTC. If another
  service uses UDP 8189, choose an unused `BATTER_RTC_PORT` before starting
  Compose. See [remote viewing](#remote-viewers-on-slow-links).

**Don't run `adb` on the box itself.** Batter runs its own `adb` inside the
container, and only one `adb` can hold a USB phone at a time. If `adb` is
installed on the host, run `adb kill-server` and don't start it again.

## 2. Install

```bash
git clone https://github.com/AngelFreak/batter.git
cd batter
docker compose config --quiet
docker compose up -d --build
```

The first build takes a few minutes. Check the three services when it finishes.

```bash
docker compose ps
```

Wait for `postgres` and `batter` to show `healthy` and check that `caddy` is running.

## 3. Create the admin account — do this straight away

Open `https://<box-ip>` in a browser (LAN IP, NetBird IP or name — any works).
The browser warns about the certificate the first time; see
[step 6](#6-https-certificate) to make that go away, or click through for now
(Chrome: **Advanced → Proceed**). The first visit shows **Create admin
account**. Pick a username and a strong password (8+ characters) and submit;
you're logged in.

Until this is done, *anyone* who can reach the page can claim the admin
account, so do it before exposing the box to a wider network.

## 4. Add phones

1. Plug a phone in. On the phone, tap **Allow** on the **Allow USB debugging?**
   prompt and tick **Always allow from this computer**. (This is remembered
   across Batter updates.)
2. In Batter, click **Add Device** → **Scan for devices**. If the phone isn't
   listed yet, wait a few seconds and scan again — it can take a moment after
   plugging in.
3. Select it and follow the wizard (validate → details → groups → access).
4. Click the phone's card to open the live view.

## 5. Users and access

Create users under **Users** (admin only). Roles:

| Role | Can do |
|---|---|
| **admin** | Everything, on every device. Manages users, teams and groups. |
| **operator** | Register new devices. Device access as granted. |
| **viewer** | Only devices they've been granted. |

Per-device (or per-group / per-team) grants decide what a non-admin can do:

| Grant | Allows |
|---|---|
| **view** | Watch the screen. |
| **control** | Also touch/type, wake, stop the session, push files, install APKs. |
| **manage** | Also rename or delete the device in Batter. |

## 6. HTTPS certificate

Batter always serves HTTPS (browsers only allow live video on secure pages). A
built-in Caddy issues certificates from its own local certificate authority for
whatever address you open the box by, so there's nothing to configure — but
browsers don't know that authority yet, hence the warning.

Trust it once per computer to get rid of the warning:

1. Download `https://<box-ip>/ca.crt` (click through the warning this once).
2. Install it as a trusted root:
   - **macOS:** double-click it → Keychain Access opens → double-click the
     "Caddy Local Authority" certificate → **Trust → Always Trust**.
   - **Windows:** double-click it → **Install Certificate → Local Machine →
     Place all certificates in: Trusted Root Certification Authorities**.
   - **Linux (Chrome/Chromium):** Settings → Privacy and security → Security →
     Manage certificates → Authorities → **Import**, tick "Trust this
     certificate for identifying websites".
   - **Linux (system-wide, e.g. curl):** `sudo cp ca.crt /usr/local/share/ca-certificates/batter.crt && sudo update-ca-certificates`
3. Restart the browser.

The authority's key stays on the box (in the `caddy_data` volume) and is kept
across updates, so this is a one-time step per computer.

Ports 3000 (the web app) and 8080 (the API) are plain HTTP and only reachable
from the box itself. Caddy serves HTTPS on port 443 and redirects port 80.
It forwards API requests and WebSockets to port 8080 and the UI to 3000.
[WebRTC video](#remote-viewers-on-slow-links) uses a separate encrypted
UDP connection to the box on port 8189.

## 7. Phone network (ethernet)

Phones can get internet only over a wired network that Batter runs. Each
phone gets a USB-C ethernet adapter; the adapters go into a switch plugged
into a **second network port** of the box (NIC2). Batter is that network's
DHCP server and router: Android sees a real ethernet connection (so apps work
in airplane mode too), and Batter lets each phone out only through the
WireGuard tunnel of the VPN profile chosen for it under **Edit Device →
Internet**. Phones on USB are for setup and control only: they get no
internet. The hardware and a shopping list are in the
[README](../README.md#hardware).

What each phone on the network can reach:

| Phone has | It reaches |
|---|---|
| No VPN profile | Nothing (only DHCP from Batter). |
| A profile | The internet through that profile's tunnel, DNS included (queries go to the profile's `DNS =` server). |
| A profile whose tunnel is down or disabled | Nothing: there is no direct fallback. |

Never reachable from a phone: Batter's web app and API, the database, the
box itself (on any address or protocol: while Batter uses NIC2, the box has no
interface on the phone network at all), the box's own LAN (NIC1) or the
internet directly. IPv6 is not offered or forwarded. Batter's own connections
to the phones (adb) work. Other devices on the switch, such as the switch's
own management interface, get an address but nothing else, and are listed as
"not a phone" under **Admin → Phone network**.

### How it works, and the privileges it needs

When an admin picks NIC2, Batter moves it from the box into the batter
container's own network namespace (renamed `phonelan`). The firewall for it
is installed first, and the container's IP forwarding is only turned on once
the port is up. Turning the phone network off, or picking another port, moves
the NIC back to the box **down**, under its own name, and removes every
firewall table, rule and forwarding setting Batter added. Batter never adds
anything to the box's own networking.

To see and move the box's NICs, the batter container runs with `pid: host`
(in `docker-compose.yml`), in addition to `privileged: true`, which it already
needed for USB and WireGuard. With it, Batter enters the box's network
namespace through `/proc/1/ns/net` (with `nsenter`) to list the NICs and move
the chosen one; it runs nothing else there. `pid: host` also lets the
container see (and, being privileged, signal) the box's processes. The Docker
socket is not mounted.

If the batter container stops, a graceful stop gives the NIC back to the box
down. If the container dies abruptly, the kernel returns the NIC to the box
when the container's namespace goes away, closing it on the way, so it
should arrive down (under the name `phonelan`; check it once, as below). Either way Batter takes it again,
matched by its MAC address, when it starts. A USB NIC that is unplugged and
plugged back in is taken again automatically; while it is missing, the phone
network is off and **Admin → Phone network** says so.

### Keep the box's hands off NIC2

While Batter is stopped, NIC2 is back on the box. If something on the box
then brings it up (NetworkManager, systemd-networkd, netplan, ifupdown), the
box gets an
address on the phones' switch (at least an IPv6 link-local one), and phones
can reach the box directly: its SSH, Batter's HTTPS, anything listening.
So the box must not manage NIC2 at all. **Admin → Phone network** warns if
Batter finds NIC2 up on the box, or sees the box bring it up after giving it
back.

Find NIC2's name and MAC with `ip link`. Then:

- **NetworkManager** (most desktops, many servers):

  ```bash
  printf '[keyfile]\nunmanaged-devices=mac:aa:bb:cc:dd:ee:ff\n' | sudo tee /etc/NetworkManager/conf.d/90-batter-phones.conf
  sudo systemctl reload NetworkManager
  nmcli device status   # NIC2 shows "unmanaged"
  ```

  Use the MAC, not the name: Batter gives the NIC back as `phonelan` after a
  crash. Also delete any connection profile for it (`nmcli connection show`,
  `sudo nmcli connection delete <name>`).

- **netplan** (Ubuntu Server): make sure no file in `/etc/netplan/` mentions
  NIC2, and that no `match:` block (such as `match: {name: "en*"}` with
  `dhcp4: true`) catches it. Then `sudo netplan apply`.

- **systemd-networkd** (Ubuntu Server and others; netplan writes its config
  for it): check with `networkctl list`. If NIC2's SETUP column says anything
  but `unmanaged`, a `.network` file matches it, even when nothing you wrote
  names it: `networkctl status <NIC2>` shows which (**Network File**). On
  some boxes it's `/run/systemd/network/zzzz-dracut-default.network`, which
  the initramfs leaves behind and which runs DHCP on every physical port. It
  is recreated at each boot, so don't edit it; instead add a file that sorts
  first and marks NIC2 unmanaged by its MAC:

  ```bash
  printf '[Match]\nMACAddress=aa:bb:cc:dd:ee:ff\n\n[Link]\nUnmanaged=yes\n' | sudo tee /etc/systemd/network/00-batter-phones.network
  sudo networkctl reload
  sudo ip link set <NIC2> down
  networkctl list <NIC2>   # SETUP shows "unmanaged"
  ```

- **ifupdown** (`/etc/network/interfaces`): remove any `auto`/`allow-hotplug`
  and `iface` lines for NIC2.

Check with the box running Batter and NIC2 picked: `ip link` on the box no
longer lists NIC2 (it is inside the container). With Batter stopped
(`docker compose stop batter`), `ip link show <NIC2>` (or `phonelan`) shows
it `DOWN` and `ip addr show <NIC2>` shows no addresses.

### Turn it on

1. Plug the switch into NIC2 (see [the phone switch](#the-phone-switch-use-a-managed-switch-with-port-isolation)
   below) and make sure the box doesn't manage NIC2 (above).
2. In Batter, open **Admin → Phone network** (also offered right after the
   admin account is created). Pick NIC2 from the list and click **Apply**.
   The list shows only the box's physical wired ports; the one carrying the
   box's own internet, and any with addresses or routes on the box, are shown
   as unusable with the reason.
3. Give each VPN profile a `DNS =` line (**Admin → VPN**): the phones' DNS
   queries go to that server, through the tunnel.

The phone network is `10.77.0.0/24`: Batter is `10.77.0.1`, phones get
`10.77.0.100`-`10.77.0.250`, and each adapter keeps its address for good. If
that subnet is used elsewhere on your networks, set `PHONE_LAN` and
`PHONE_LAN_POOL` in `.env` (see [`.env.example`](../.env.example)).

### Move a phone to ethernet

1. Add the phone as usual over USB (**Add Device**), or open an existing
   one's **Edit Device**.
2. At the **Ethernet** step (or in Edit Device) click **Switch to
   ethernet** while the phone is still on USB. This turns on adb over the
   network (port 5555) and removes the old reverse-tethering app.
3. Unplug USB, plug in the adapter (with its charger). Within a few seconds
   Batter finds the phone on the network and shows it as **Ethernet ·
   10.77.0.x**. Everything (live view, audio, files, APKs, screen lock) works
   as on USB.
4. Choose its VPN profile under **Edit Device → Internet**.

**Unplugging and re-plugging an adapter** is fine: when the adapter asks
for its address again, Batter drops its old adb connection to the phone and
makes a new one, so live view works again within a few seconds.

**After a phone restarts**, Android turns adb over the network off again, and
only a computer on USB can turn it back on (without root there is no way to
make it stick). The phone keeps its network and VPN, but Batter can't control
it: its card shows **Restarted · needs USB**, the Devices page lists it, and
its live view shows the steps instead of the screen. Click **Reconnect** and
follow them; each step turns green when Batter sees it done:

1. Take the adapter out and plug the phone into USB (tap **Allow** if the
   phone asks to allow USB debugging).
2. Click **Switch to ethernet**.
3. Unplug USB and put the adapter back. The live view starts by itself.

A phone on USB is always controllable over USB. To keep restarts rare, turn
off scheduled restarts on the phone (Samsung: **Device care → Auto
optimisation → Auto restart**).

### The phone switch: use a managed switch with port isolation

Phones plugged into the same switch can reach each other directly. That
traffic never passes through the box, so Batter's VPN and firewall can't stop
it. A phone could, for example, open connections to another phone's apps. To
close this, use a managed switch with **port isolation**: isolated ports can
only talk to the uplink port (the box), never to each other.

An unmanaged switch works, but leaves phone-to-phone traffic open.

**What to buy.** A small Ubiquiti UniFi switch is a good fit:

- **UniFi Switch Flex Mini** (USW-Flex-Mini): 5 gigabit ports, so 1 to the box
  and 4 phones. Powered by USB-C or PoE.
- For more phones (up to 7), the **UniFi Switch Lite 8 PoE** (USW-Lite-8-PoE):
  8 ports. Any bigger UniFi switch works too; check that its tech specs list
  port isolation.

Any other brand works if it has "port isolation" or "protected ports".

**UniFi switches need the UniFi Network app.** They have no web page of their
own; you set them up from the UniFi Network app (a UniFi gateway, a Cloud Key,
or the free UniFi Network Server software on a laptop). Settings are stored on
the switch, so it keeps isolating after the app is gone.

1. Plug the switch into a normal network where the UniFi Network app can see
   it, and **adopt** it.
2. Go to **UniFi Devices** → the switch → **Ports**.
3. For each port a phone will use: select the port, and under
   **Profile Overrides** turn on **Port Isolation**. Apply.
4. Leave the port that goes to the box **not isolated**, or nothing reaches
   the box.
5. Move the switch to the box: the uplink port to the box's phone network
   port, phones on the isolated ports. **Nothing else goes on this switch**:
   not your router or home network. A router there hands the phones addresses
   and internet directly, past Batter and the VPN.
6. Give the switch its own power (the Flex Mini takes a USB-C charger). If it
   was powered over PoE from the network you adopted it on, it goes dark when
   you unplug that cable.

The app will show the switch as offline from then on. That's expected;
isolation keeps working. If you ever need to change it, plug the switch back
into the app's network, or factory-reset it (hold the reset button about 10 s)
and start over.

The switch asks Batter's phone network for an address like any other device.
It gets one, but no internet, the same as a phone without a VPN profile.

**Check it works** (needs two phones on the switch, both connected in Batter).
From the box, ping phone B from phone A:

```bash
docker compose exec batter adb -s <phoneA-ip>:5555 shell ping -c 2 -W 2 <phoneB-ip>
```

With isolation on, this gets no replies (`100% packet loss`). If phone B
answers, isolation isn't on for those ports.

### What Batter can't enforce

Batter controls everything that passes through it, but phones on the same
switch can also talk to **each other directly**, without passing Batter.
Only the switch can stop that (port isolation, above). Without it, a phone
could reach another phone's open ports, or pose as another phone's adapter
(same MAC and address) to use that phone's VPN profile.

Batter does stop: a device on the switch borrowing another phone's address
(each phone's traffic must come from its own adapter's MAC), devices that
aren't a phone with a profile getting anywhere, and any phone reaching
Batter, the box or anything else except through its tunnel. It can't stop
the box itself from bringing NIC2 up while Batter is stopped; that's the
"keep the box's hands off NIC2" step.

## 8. Day-to-day

```bash
docker compose logs -f batter     # follow logs
docker compose restart batter     # restart the app (data is kept)
docker compose down               # stop everything (data is kept)
docker compose up -d              # start again
```

### Updating

```bash
git pull
docker compose up -d --build
```

Database changes are applied automatically when the new version starts. Users
stay logged in; open live views reconnect by themselves within a few seconds.

The image builds scrcpy-server 5.0.1 with Batter’s [live encoder controls](../scripts/scrcpy/live-rate.patch).
The first build needs access to GitHub and Google’s Android SDK downloads.
The SDK build tools run on Linux x86_64, so ARM builders need amd64 emulation.
Batter sends the server to each phone over ADB when the session starts.
No manual phone installation or version override is needed. Keep the
server and backend versions matched when building outside Docker.

### Backups

The database is the only thing that needs backing up:

```bash
docker compose exec postgres pg_dump -U batter batter > batter-$(date +%F).sql
```

The dump contains the VPN profiles' WireGuard private keys (anyone holding
it can use those VPN accounts), so store it as you would a password: not
world-readable, not in a shared folder, and encrypted if it leaves the
server.

Restore into a fresh install:

```bash
docker compose up -d postgres
docker compose exec -T postgres psql -U batter batter < batter-YYYY-MM-DD.sql
docker compose up -d
```

The other volumes rebuild themselves if lost: `batter_data` (screenshot cache
and the login-token secret — losing it just logs everyone out) and `adb_keys`
(phones ask to **Allow USB debugging** once more).

## 9. Optional settings

Everything has a working default; see [`.env.example`](../.env.example) for the
full list. The ones you might touch:

| Setting | Default | When to change it |
|---|---|---|
| `BATTER_PORT` | `127.0.0.1:3000` | Only for direct plain-HTTP access to the app port. |
| `BATTER_API_PORT` | `8080` | If port 8080 is already taken on the box (it is bound on 127.0.0.1 only). |
| `BATTER_RTC_PORT` | `8189` | UDP port for WebRTC. Compose publishes the same port on the host. |
| `BATTER_RTC_IP` | automatic | Set to the box's NetBird IPv4 address when using a DNS name through Docker. |
| `LOG_LEVEL` | `info` | `debug` when troubleshooting. |
| `ALLOWED_ORIGINS` | same host only | Only if the UI is served from another domain. |

### Remote viewers on slow links

For 4G, start with one phone in the focused viewer and **Quality → Mobile**.
NetBird carries the connection between the viewer and the server. You can
test this with a USB phone before configuring a phone LAN or WireGuard exit.

#### Configure the server

| From the viewer to the server | Purpose |
|---|---|
| TCP 443 | HTTPS, WebRTC signaling, control, audio and fallback video |
| UDP 8189, or your `BATTER_RTC_PORT` | Encrypted WebRTC video and receiver feedback |
| TCP 80, optional for viewers | Redirects HTTP requests to HTTPS |

Allow the required traffic between the viewer and the server in NetBird.
The supplied Compose file publishes UDP on all host interfaces. Restrict
access to intended networks. No public router port forward or external
STUN/TURN service is needed.

**Using an IPv4 URL** — Open `https://<server-netbird-ip>`. Leave
`BATTER_RTC_IP` unset so the server advertises the IP in the request.

**Using a DNS name through Docker** — Edit the existing `.env` in the
repository root, or create one. Replace the example address with the
server's NetBird IPv4 address. This setting overrides automatic detection
for every viewer, including LAN viewers.

```dotenv
BATTER_RTC_IP=100.80.12.34
BATTER_RTC_PORT=8189
```

The IP setting controls the address sent to browsers. The port setting
controls both the container listener and the published UDP port. After a
change, recreate the app service from the repository root.

```bash
docker compose config --quiet
docker compose up -d --build batter
docker compose ps
docker compose port --protocol udp batter 8189
docker compose logs --tail=100 batter | grep -E 'WebRTC|live video|video rate update'
```

Substitute your configured port for 8189. Expect a published UDP port and
a `WebRTC listening` startup message. These confirm the server setup.
Verify the complete path from a remote browser next.

#### Verify playback and read the header

1. Open a phone card from the remote computer and scroll for 10–15 seconds.
   Look for **WebRTC**. Dashboard tiles, multi-view and the multiplexer use
   WebSocket video by design.
2. Watch the measurements while the screen changes. The WebRTC viewer samples
   [browser statistics](https://www.w3.org/TR/webrtc-stats/) about every two
   seconds while the tab is visible. Some browsers omit individual fields.

   | Measurement | How to read it |
   |---|---|
   | Target | Initial bitrate or latest target accepted by the phone. The selected quality is its ceiling. |
   | Received | Video payload in kbps over the latest interval. A still phone can send almost nothing. Allow extra capacity for audio, keyframes and the VPN. |
   | RTT | Round-trip time on the selected WebRTC path. Actual tap-to-screen time also includes phone processing, encoding, decoding and display. |
   | Loss | Estimated percentage of missing packets in the latest interval. Look for repeated loss while scrolling. |
   | Jitter | Variation in video packet arrival times, in milliseconds. |
   | FPS | Recent frames painted on the canvas per second during motion. The last reading may remain visible on a still screen. |

3. Compare the same gesture on Wi-Fi and 4G with the same quality selected.
   Run `netbird status -d` on a peer and check the connection to the other
   peer using the [NetBird troubleshooting guide](https://docs.netbird.io/help/troubleshooting-client).
   The viewer's **WebRTC** label alone cannot tell you whether NetBird
   has a direct or relayed path.

#### Recovery and bandwidth

The browser remembers your quality choice. [Mobile](../README.md#netbird-and-4g)
targets 0.8 Mbps at up to 768 pixels on the long edge and 30 fps. Use Low
for sharper text when the connection has headroom. All viewers of one phone
share the encoder. A manual quality change restarts it for everyone.

Automatic changes use the running encoder and keep video, control and
audio connected. They preserve the resolution and frame rate limits.
Only a single focused WebRTC viewer with no other video subscribers can
trigger changes. Close extra tabs and dashboard previews for that phone
when testing.

- Three consecutive active receiver reports with about 4% loss or more can
  lower the target one step, no more often than every three seconds.
- Recovery takes at least 12 consecutive active reports with very low loss
  and jitter below 30 ms, and at least 15 seconds since the last step.
  Idle reports interrupt the streak. The browser's two-second measurement
  display is separate from this feedback.
- The steps are 0.4, 0.8, 1.5, 2.5, 4, 6 and 8 Mbps, capped at your saved
  quality. On Mobile, look for a change from 800 to 400 kbps and back.

To check support, start a session and look for `live video rate control available`
in the logs. Watch for `live video target updated` during sustained loss and
recovery. Keep scrolling and check that input and audio continue during the
change. The target records a successful encoder request. Actual throughput
depends on the screen content and the phone’s codec. Stock scrcpy-server
5.0.1 runs at a fixed target. If a codec rejects a request, Batter retains
the last accepted target.

If WebRTC cannot start within four seconds, disconnects for two seconds or
keeps receiving packets without decoding frames for three busy samples,
Batter falls back to **WebSocket**. A still screen alone does not trigger
the decoder check. WebSocket video uses browser acknowledgments to limit
queued frames through Caddy. Audio and input keep their own connections.

On a supported browser, press **Retry WebRTC** in the header after fixing
connectivity. The WebSocket video stays open until the first WebRTC picture
arrives. A failed retry leaves the working stream in place.

Mute audio to stop receiving audio payloads. Each active thumbnail targets
0.25 Mbps at 5 fps unless another viewer has already opened the phone at
full quality. The dashboard pauses distant tiles and hidden tabs.

## 10. Troubleshooting

| Problem | Fix |
|---|---|
| **Scan for devices** finds nothing | Check the phone shows the USB debugging prompt and tap **Allow**. Make sure no `adb` runs on the host (`adb kill-server`). Re-plug the cable, wait a few seconds, scan again. |
| Phone shows as **unauthorized** | Unlock the phone and accept the **Allow USB debugging?** prompt. |
| HTTPS works but the focused viewer shows **WebSocket** | Check the [UDP port and advertised IPv4 address](#configure-the-server). Try opening the NetBird IP directly with `BATTER_RTC_IP` unset. After correcting the path, select **Retry WebRTC**. |
| **Retry WebRTC** is missing | The button appears during WebSocket playback in a focused viewer with WebRTC and video frame callback support. Try a current Chrome browser over HTTPS. |
| Compose reports a UDP port conflict | Set `BATTER_RTC_PORT` to an unused port, allow that UDP port through NetBird and recreate the service. |
| Target stays high during sustained loss | Check for **WebRTC**, close other views of that phone and look for `video rate update rejected` in `docker compose logs batter`. Select Mobile manually if needed. |
| Video stays on "connecting" | Check `docker compose logs batter` for scrcpy errors, and that the phone is still listed by **Scan for devices**. |
| Live view says **needs-https** | You opened `http://…:3000`; use `https://<box-ip>` instead. |
| Certificate warning every time | Trust `https://<box-ip>/ca.crt` as in step 6, then restart the browser. |
| HTTPS doesn't load | Ports 80 and 443 must be free on the box: `sudo ss -ltnp 'sport = :443'`. Check `docker compose logs caddy`. |
| Pages load but nothing works (API errors 502) | Port 8080 on the box may be taken by something else: `sudo ss -ltnp 'sport = :8080'`. Set `BATTER_API_PORT` to a free port in `.env` and `docker compose up -d`. |
| `batter` container isn't `healthy` | `docker compose logs batter` — a database or migration error is printed at startup. |
| Phone on ethernet gets no address | Check the adapter's link light, and that the switch is on the port picked under **Admin → Phone network** and that page says it's on. `docker compose logs batter \| grep lan` shows DHCP and firewall errors; if the firewall can't be installed, Batter keeps the port down rather than run it open. |
| **Admin → Phone network** says unavailable | The batter container needs `pid: host` (it's in the shipped `docker-compose.yml`); check you haven't overridden it. |
| **Admin → Phone network** warns the box manages the port | Something on the box (NetworkManager, systemd-networkd, netplan, ifupdown) brings NIC2 up. Set it unmanaged as in "Keep the box's hands off NIC2". |
| Nothing on the switch gets an address | `docker compose exec batter cat /sys/class/net/phonelan/carrier` prints `0`: no cable link reaches the box. Check the switch has power and its uplink is in the box's phone network port, not the box's own port. |
| Phone shows **Restarted · needs USB** | It restarted, which turns adb over the network off. Click **Reconnect** and follow the steps (USB, **Switch to ethernet**, adapter back). |
| Phone on ethernet has no internet | It needs a VPN profile (Edit Device → Internet), and that profile's tunnel must be up (Admin → VPN, **Check exit IP**). |
