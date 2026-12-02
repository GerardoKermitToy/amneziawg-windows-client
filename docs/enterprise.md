# Enterprise Usage

AmneziaWG for Windows has been designed from the ground-up to make full use of standard Windows service, ACL, and CLI capabilities, making AmneziaWG deployable in enterprise scenarios or as part of Active Directory domains.

### Installation

While consumer users are generally directed toward [wireguard-installer.exe](https://download.wireguard.com/windows-client/wireguard-installer.exe), this installer simply takes care of selecting the correct MSI for the architecture, validating signatures, and executing it. Enterprise admins can instead [download MSIs directly](https://download.wireguard.com/windows-client/) and deploy these using [Group Policy Objects](https://docs.microsoft.com/en-us/troubleshoot/windows-server/group-policy/use-group-policy-to-install-software). The installer makes use of standard MSI features and should be easily automatable. The additional MSI property of `DO_NOT_LAUNCH` suppresses launching WireGuard after its installation, should that be required.

### Tunnel Service versus Manager Service and UI

The "manager service" is responsible for displaying a UI on select users' desktops (in the system tray), and responding to requests from the UI to do things like add, remove, start, or stop tunnels. The "tunnel service" is a separate Windows service for each tunnel. These two services may be used together, or separately, as described below. The various commands below will log errors and status to standard error, or, if standard error does not exist, to standard output.

### Tunnel Service

A tunnel service may be installed or uninstalled using the commands:

```text
> amneziawg /installtunnelservice C:\path\to\some\myconfname.conf
> amneziawg /uninstalltunnelservice myconfname
```

This creates a service called `AmneziaWGTunnel$myconfname`, which can be controlled using standard Windows service management utilites, such as `services.msc` or [`sc`](https://docs.microsoft.com/en-us/windows-server/administration/windows-commands/sc-query).

Tunnel services remain installed when stopped, disabled, or terminated by an error. The manager reuses an existing service when activating a tunnel instead of deleting and recreating it. Deactivating a tunnel in the UI, or quitting with tunnels stopped, disables a service with restart recovery actions so that a queued recovery attempt cannot reactivate it; without restart recovery, automatic start is changed to manual start. Activating a tunnel restores automatic start. A service is removed only by an explicit tunnel deletion request or `/uninstalltunnelservice`.

If the configuration filename ends in `.conf`, it is interpreted as a normal [`awg-quick(8)`](https://github.com/amnezia-vpn/amneziawg-tools/blob/master/src/man/wg-quick.8) configuration file. If it ends in `.conf.dpapi`, it is considered to be that same configuration file, but encrypted using [`CryptProtectData(bytes, "myconfname")`](https://docs.microsoft.com/en-us/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata).

The tunnel service may be queried and modified at runtime using the standard [`awg(8)`](https://github.com/amnezia-vpn/amneziawg-tools/blob/master/src/man/wg.8) command line utility. If the configuration file is a `.conf.dpapi` one, then Local System or Administrator permissions is required to interact with it using `awg(8)`; otherwise users of `awg(8)` must have Local System or Administrator permissions, or permissions the same as the owner of the `.conf` file. Invocation of `awg(8)` follows usual patterns on other platforms. For example:

```text
> awg show myconfname
interface: myconfname
  public key: lfTRXEWxt8mZc8cjSvOWN3tqnTpWw4v2Eg3qF6WTklw=
  private key: (hidden)
  listening port: 53488

peer: JRI8Xc0zKP9kXk8qP84NdUQA04h6DLfFbwJn4g+/PFs=
  endpoint: 163.172.161.0:12912
  allowed ips: 0.0.0.0/0
  latest handshake: 3 seconds ago
  transfer: 6.55 KiB received, 4.13 KiB sent
```

The `PreUp`, `PostUp`, `PreDown`, and `PostDown` configuration options may be specified to run custom commands at various points in the lifetime of a tunnel service, but only if the correct registry key is set. [See `adminregistry.md` for information.](adminregistry.md)

### Manager Service

The manager service may be installed or uninstalled using the commands:

```text
> amneziawg /installmanagerservice
> amneziawg /uninstallmanagerservice
```

This creates a service called `AmneziaWGManager`, which can be controlled using standard Windows service management utilites, such as `services.msc` or [`sc`](https://docs.microsoft.com/en-us/windows-server/administration/windows-commands/sc-query).

When executing `amneziawg` with no arguments, the command first attempts to show the UI if the manager service is already running; otherwise it starts the manager service, waits for it to create a UI in the system tray, and then shows the main manager window. Therefore, `amneziawg /installmanagerservice` is suitable for silent installation, whereas `amneziawg` alone is suitable for interactive startup.

The manager service monitors `%ProgramFiles%\AmneziaWG\Data\Configurations\` for the addition of new `.conf` files. Upon seeing one, it encrypts the file to a `.conf.dpapi` file, makes it unreadable to users other than Local System, confers the administrator only the ability to remove it, and then deletes the original unencrypted file. (Configurations can always be _exported_ later using the export feature of the UI.) Using this, configurations can programmatically be added to the secure store of the manager service simply by copying them into that directory.

The UI is started in the system tray of all builtin Administrators when the manager service is running. A limited UI may also be started in the system tray of all builtin Network Configuration Operators, if the correct registry key is set. [See `adminregistry.md` for information.](adminregistry.md)

### Service Startup and Recovery

Installing or activating a stopped service configures default recovery actions if no actions are present: restart after 5 seconds, 15 seconds, and 60 seconds on successive failures, then take no further action. The failure count resets after 24 hours without failures. Recovery includes service-reported errors (nonzero exit codes), not just process crashes. Existing recovery policies, including an explicit no-action policy, are left unchanged.

The manager installer reuses an existing stopped manager service, updating only its executable command line when needed. It preserves its startup mode, delayed-start setting, dependencies, account, and other service settings, and reports startup and recovery-configuration errors. Installing a new service uses ordinary automatic start; delayed automatic start is not enabled implicitly.

Existing services receive the default recovery policy the next time they are installed or activated while stopped through this client. Replacing the executable or merely opening an already-running UI does not change their SCM configuration. Recovery actions do not guarantee a retry for every initial failure to connect to SCM (events 7009/7000); diagnosing a pre-dispatcher boot timeout still requires a trace of the failed boot. Delaying tunnel startup can leave traffic unprotected until the VPN starts, so enable it only with that trade-off understood.

### Diagnostic Logs

The manager and all tunnel services produce diagnostic logs in a shared in-memory ringbuffer holding the most recent 2048 entries. No `Data\log.bin` file is created, opened, or updated. The buffer is shared across Windows sessions and disappears when the last process using it exits; logs do not survive a reboot. Existing `log.bin` files from older versions are not read or deleted automatically.

The log is shown in the UI. Saving it to disk is an explicit action using the UI's Save button or redirecting `/dumplog` output. Administrators can dump the live buffer to standard out while a manager or tunnel service is running:

```text
> amneziawg /dumplog > C:\path\to\diagnostic\log.txt
```

Alternatively, the log can be tailed continuously, for passing it to logging services:

```text
> amneziawg /dumplog /tail | log-ingest
```

Or it can be monitored in PowerShell by piping to `select`:

```text
PS> amneziawg /dumplog /tail | select
```
