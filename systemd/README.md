# pia-tools: systemd components

Contains configuration elements for using [Private Internet Access][PIA] wireguard tunnels with
**systemd-networkd**.

Assumes:

- You have an account with [PIA][]
- You use **systemd-networkd** for your network stack
- You have installed the accompanying go tools:

        $ GOBIN=/usr/local/bin go install github.com/nebularg/pia-tools/cmd/pia-setup-tunnel@latest
        $ GOBIN=/usr/local/bin go install github.com/nebularg/pia-tools/cmd/pia-portforward@latest

[PIA]: https://privateinternetaccess.com

## Installation

1. Clone the repo and copy or link the files into place

    <pre><code>
    $ <i>repo</i>=~/Code/pia-tools
    $ git clone https://github.com/nebularg/pia-tools $<i>repo</i>
    $ ln -s $<i>repo</i>/systemd/system/*.{timer,service} /etc/systemd/system/
    $ cp $<i>repo</i>/systemd/network/*.tmpl /etc/systemd/network/
    $ cp $<i>repo</i>/systemd/pia.conf /etc/pia.conf
    $ mkdir /var/cache/pia/
    </code></pre>

2. Edit `/etc/pia.conf` and set variables according to your setup. For
   `PIA_REGION` you can use the included `pia-listregions` utility to choose
   a region id with a low latency and the desired feature set, or, simply
   specify the special region "auto" to select the region with the lowest
   latency (and also having wireguard and port forwarding). You can also give
   a comma-separated list of region ids to use the one with the lowest latency.

   To use the `pia-listregions` tool, install then run it like this:

        $ GOBIN=/usr/local/bin go install github.com/nebularg/pia-tools/cmd/pia-listregions@latest
        $ /usr/local/bin/pia-listregions
        ID                    NAME                                LATENCY    GEO?  PF?
        ==============        =======================             =========  ====  ===
        us_south_dakota-pf    US South Dakota                     43 ms
        us_new_york_city      US New York                         49 ms
        us_missouri-pf        US Missouri                         49 ms       ✓
        us_wisconsin-pf       US Wisconsin                        49 ms       ✓
        us-newjersey          US East                             51 ms
        us-brooklyn           US Brooklyn                         52 ms
        us_maine-pf           US Maine                            53 ms       ✓
        us-baltimore          US Baltimore                        53 ms       ✓
        ...

3. Edit the `/etc/systemd/network/*.tmpl` files to define how your tunnel will
   be configured. The provided template files use policy routing to send IPv4
   traffic through the tunnel, and add PIA's provided DNS servers to
   **systemd-resolved**. This may or may not be what you want; if not, edit
   them. If you can't figure out the template language, read up on go's
   `text/template` package.

   So that a tunnel that has gone down can be replaced, the `pia` user and
   **systemd-resolved** can still use your physical interface's default route.
   Add PIA's domains to that interface's `.network` file, and make sure that
   its `rp_filter` is `0` or `2`:

        [Network]
        Domains=~privateinternetaccess.com ~piaservers.net

4. If you wish, adjust the `.timer` files to change the timing of when the
   scripts are run.

5. If you wish to run scripts when the forwarded port is set or refreshed
   (e.g. to tell a bittorrent client about it), uncomment the
   `PF_SCRIPT_DIR=` line in `/etc/pia.conf`. Scripts in the directory
   must be executable, owned by root and not writable by group or others
   (e.g. mode 755), and so must the directory itself.

6. Enable the timers. Use whatever interface name you want in place of `wgpia0`.

        $ systemctl enable --now pia-reset-tunnel@wgpia0.timer
        $ systemctl enable --now pia-pf-refresh@wgpia0.timer

7. If you don't wish to use the port forwarding setup, then you don't need
   `pia-pf-refresh@.timer`. In this case, you might also want to also edit
   `pia-reset-tunnel@.service` since it also reconfigures the forwarded port
   after the new tunnel comes back up. If you don't install the `pia-portfward`
   binary, the port forwarding configuration will fail harmlessly.

8. If you want to get your tunnel up now, run the reset service by hand as
   follows. This service requests a new configuration, then tears down the
   existing interface and builds a new one (as it is intended to reconfigure
   the tunnel with a completely new private key and, hopefully, a different
   public ip address). If the request fails, the existing interface is left in
   place. If the interface doesn't already exist, the tear-down steps will fail
   harmlessly.

        $ systemctl start pia-reset-tunnel@wgpia0.service

9. Test your setup:

        $ ping 10.0.0.242
