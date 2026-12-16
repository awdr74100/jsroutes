# Security Policy

## Reporting a vulnerability

Please do not open a public issue. Use
[private vulnerability reporting](https://github.com/awdr74100/jsroutes/security/advisories/new)
instead. You will get an acknowledgement within 3 days and an assessment
of impact; please keep the report private until a fix is released.

Only the latest release receives security fixes.

## What jsroutes guarantees

jsroutes reads pages and scripts that a website controls, so everything it
fetches is untrusted input.

- **Scripts are never executed.** They are read as text.
- **Work is bounded.** Each page has a request budget (`-max-requests`:
  every request written counts, redirects and the HTTP client's own retries
  included; past it, no new connection is opened, and a connection
  already open writes no byte of the request) and a byte budget of
  256 MiB; each script is cut at 16 MiB;
  inline scripts past 64 are joined into one; the number of script names
  and chunk ids followed per page is capped; parsing is linear-time and
  stops when the run is interrupted. Pages are fetched `-c` at a time, but
  their scripts are read only up to one page's budget at a time, so `-c`
  does not multiply the memory reading takes. Connections and TLS
  handshakes time out, and a page's connections are never pooled.
- **Credentials stay on the page's site.** Headers given with `-H` are sent
  only to the page's own site (its registrable domain), never over plain
  HTTP when the page was HTTPS, and are removed from any redirect that
  leaves the site. `Referer` is never sent.
- **Public pages cannot reach private networks.** Whether a page is
  public is decided by the address its own connection reached, not by a
  separate lookup, so DNS rebinding cannot make a public page pass for a
  private one. For a public page, requests to loopback, private,
  link-local (including cloud metadata at 169.254.169.254), shared,
  reserved and NAT64-mapped addresses are refused, and so are its
  redirects there. The check is made on the address actually connected
  to, so a name that resolves there, or is rebound to it, is refused too.
  Pages on private addresses keep their own connection pool, so a
  connection opened for one is never reused for a public page. A proxy is
  dialled only by the requests that chose it.
- **Redirects are held.** A script's redirects stay within `-scope`, the
  page's own within its site (any host with `-scope all`); every hop is
  counted against the budget.
- **Requests are GET only**, at most `-rate` per second to each host and
  port;
  time spent waiting for the rate is not counted against `-timeout`.
- **Output cannot be forged by a site.** Control characters and line
  separators are written as `%XX` in routes and warnings, and escaped in
  JSON. User names and passwords in URLs are printed nowhere, and a
  malformed `-H` is refused without repeating it.

### Limits of these guarantees

- **Through a proxy** - `-proxy`, or `HTTPS_PROXY` / `HTTP_PROXY` from the
  environment - jsroutes connects only to the proxy. It still refuses
  hosts that are private by their form (IP addresses in every form a
  resolver accepts - `127.1`, `0x7f.1`, `2130706433` - `localhost`,
  `*.local`, `*.internal`, `*.localdomain`, single-label names), but a
  public-looking name that the proxy resolves to a private address cannot
  be detected.
- A page whose own address is private (an internal target) may load
  scripts from other private addresses within `-scope`.
- Memory grows with the bytes of scripts held: up to a page's budget for
  each of the `-c` pages being fetched, a multiple of one page's budget for
  reading them, and a cache of up to 256 MiB of scripts shared by pages. Lower `-c` to hold less.

Anything that makes jsroutes crash, hang, use unbounded memory, send `-H`
headers to another site, or connect to a private address from a public
page is a vulnerability; please report it.
