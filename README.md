# LanMessenger

LanMessenger connects Windows PCs and Android devices on the same local network. It supports automatic discovery, saved connection approvals, text, emojis, local GIFs, files, media, favorites and local message history. No internet connection, cloud account or push server is required.

Both platforms run the same Go messaging engine and embedded interface. Windows uses WebView2 and a tray icon. Android uses a mobile layout in the system WebView, with Kotlin handling device permissions, file pickers, notifications and the background service.

## Contents

- [Getting started](#1-getting-started)
- [Android setup and background delivery](#android-setup-and-background-delivery)
- [System architecture](#2-system-architecture)
- [Device discovery and identity](#3-device-discovery-and-identity)
- [Connection handshake and approval](#4-connection-handshake-and-approval)
- [Sending and receiving content](#5-sending-and-receiving-content)
- [Local storage and retention](#6-local-storage-and-retention)
- [Network boundaries and firewall](#7-network-boundaries-and-firewall)
- [Troubleshooting](#8-troubleshooting)
- [Building from source](#9-building-from-source)
- [Publishing a GitHub release](#10-publishing-a-github-release)

## 1. Getting started

### Requirements

| Requirement | Details |
| --- | --- |
| Windows executable | [Windows x64](dist/LanMessenger.exe) or [Windows ARM64](dist/LanMessenger-arm64.exe) |
| Desktop renderer | The locally installed [Microsoft WebView2 Runtime](https://developer.microsoft.com/en-us/microsoft-edge/webview2/) |
| Android | [Signed APK](dist/LanMessenger.apk) for Android 10 or later, ARM64 or x86-64, with a current Android System WebView |
| Network | Two devices on a directly connected private or link-local IPv4 subnet |
| Firewall | TCP 47321 and UDP 47322 permitted for LanMessenger on the local subnet |
| Storage | A writable local app-data folder and media folder |

### Android setup and background delivery

1. Transfer [LanMessenger.apk](dist/LanMessenger.apk) to your phone and open it. If prompted, allow installation from the app you used to open this APK. You can revoke that installation permission afterward.
2. Connect to the same Wi-Fi or wired LAN as the other device. Open LanMessenger once, allow notifications, and grant [local network access](https://developer.android.com/privacy-and-security/local-network-permission) when Android asks. On Windows, allow the firewall rules described below.
3. Select the other device or tap **+** and enter its LAN IP. Android displays a stable name such as `Android-1a2b3c4d` derived from its public fingerprint. Star a device to favorite its name.
4. Tap **Request connection**. On the receiver, tap the notification or open **Requests**. Compare the fingerprints in **Device details** and **Settings → This device**, then accept or block. Both devices remember the decision.
5. Send a message, pick an emoji, or choose files or GIFs from local storage. Tap an attachment card to save a copy. The back arrow returns to your devices. Tapping a web link hands it to Android, which may open a browser or an associated app using its own network connection.

To hide the persistent listening notification, open **Settings → Hide background notification** in LanMessenger. Turn off **LAN service** in Android settings and leave **Messages and requests** enabled. Keep **Receive in background** on. To bring the notification back, use **Show background notification** and re-enable **LAN service**.

The Android settings below are enabled by default.

| Setting | Behavior |
| --- | --- |
| Receive in background | A [connected-device foreground service](https://developer.android.com/develop/background-work/services/fgs/service-types) keeps listening when you leave the screen. **Stop background** in the service notification stops background listening until you reopen the app. Turn the setting off for foreground-only use. |
| Start after reboot | Starts background reception after the first unlock, subject to Android's startup restrictions. Requires background reception. |
| Message notifications | Android displays locally generated connection requests, messages and file alerts. Tap an alert to open the conversation. Android notification permissions and channel settings also apply. |
| Save file copies | Copies sent and received attachments to **Downloads/LanMessenger**. Rename this folder or tap **Choose** to grant access to another local device folder. Cloud storage providers are excluded. |

The private key, settings, history and original attachment files stay in app-private storage excluded from Android backup. Automatic copies take additional space and are visible to users and other apps with access to the chosen folder. Retention removes history entries only. Uninstalling deletes private app data and creates a new identity on reinstall. Exported files remain. Install updates over the existing app with the same signing key to keep the identity.

Android's `INTERNET` permission enables network sockets, including LAN and loopback. The app selects non-VPN Wi-Fi and Ethernet networks, binds outgoing peer sockets to the chosen network, and checks directly connected private IPv4 subnets. The WebView loads only the app's loopback origin. No Firebase or external notification service is involved.

Android [Doze and battery restrictions](https://developer.android.com/training/monitoring-device-state/doze-standby) may suspend network access. If delivery stops, check the Wi-Fi connection, app battery settings and service notification. Reopen the app after a force-stop. Both peers must be reachable at send time. Retry failed sends when the receiver is available.

```mermaid
flowchart TD
    Open[Open Android app] --> Bound[Bind local service]
    Bound --> Core[Go messaging engine]
    Boot[Boot and unlock] --> Enabled{Startup and background enabled?}
    Enabled -->|Yes| Service[Foreground service]
    Service --> Core
    Core <-->|Local TLS| Peer[Android or desktop peer]
    Core --> Store[Private history and attachments]
    Store -->|Optional copy| Files[Downloads or local folder]
    Core -->|If allowed| Alert[Local notification]
    Alert -->|Tap| Chat[Conversation]
    Chat <-->|Loopback| Core
```

### Windows first-time setup

1. Copy the appropriate executable to a permanent folder on **both** computers, for example `C:\Apps\LanMessenger\`.
2. Run LanMessenger on each computer. The app creates its local identity and settings, opens the desktop window, and registers itself to start at Windows sign-in by default.
3. On each computer, open **Settings → Add firewall exceptions** and approve the Windows administrator prompt if firewall access is required. The app adds rules scoped to its executable and the local subnet.
4. Wait for the other computer to appear in the device list. If discovery is unavailable, choose **Add a device**, enter its private IPv4 address, and click **Find**. Each app displays its local hostname and eligible IP addresses in the sidebar.
5. Select the computer and click **Request connection**. This also authorizes replies from that computer to your device.
6. On the receiving computer, open the incoming request and choose **Accept** or **Block**. The decision is saved locally.
7. Once accepted, both users can exchange messages and attachments. Click the star in the conversation header to save the computer's hostname as a favorite.

The example below uses two computers on the same `192.168.1.0/24` subnet.

| Computer | Hostname | Example IP |
| --- | --- | --- |
| PC A | `OFFICE-PC` | `192.168.1.20` |
| PC B | `LAPTOP` | `192.168.1.42` |

### User workflow

```mermaid
flowchart TD
    Start[Run LanMessenger on both PCs] --> Firewall[Configure local firewall access if needed]
    Firewall --> Discovery{Other computer discovered?}
    Discovery -->|Yes| Select[Select device from sidebar]
    Discovery -->|No| Manual[Add device using its private IPv4 address]
    Manual --> Select
    Select --> Request[Request connection]
    Request --> Review[Recipient reviews incoming request]
    Review -->|Accept| Trusted[Save trusted device decision]
    Review -->|Block| Blocked[Save blocked device decision]
    Trusted --> Chat[Send and receive messages and files]
    Chat --> Favorite[Optional: save hostname as a favorite]
    Chat --> History[View local conversation history]
    Blocked --> NoDelivery[Incoming messages and files are rejected]
```

### Everyday operation

- Open a conversation from the sidebar. Type a message and press **Enter**, or use **Shift + Enter** for a new line.
- Click an HTTP, HTTPS, or `www.` link in a message to open it in your default browser. You can also focus the link with **Tab** and press **Enter**. LanMessenger hands the address to the operating system only when you activate the link. The browser handles the destination, including any Internet access.
- Use the emoji button to insert an emoji. Use the GIF button for a local animated GIF file, the attachment button for files, or drag files into the conversation.
- Use the star button to toggle a hostname favorite. The **Favorites** filter shows saved hostnames and their matching devices.
- Open **Device details** to see the peer's IP address and cryptographic fingerprint, or to block or unblock that device.
- To name a sender or recipient, open the conversation, select **⋯ → Device details**, enter a **Nickname** of up to 48 characters and choose **Save**. The nickname stays on this device and follows the peer's fingerprint. You can search by nickname or hostname. The original hostname remains in Device details.
- The nickname replaces the device name in the list, chat header, connection requests and notifications. Message text, filenames and previews stay visible as usual. Select **Clear → Save** to restore the hostname.
- Closing the Windows desktop window hides it in the notification area. Discovery, receiving, notifications, and retention continue while the app is running.
- Click the tray icon to reopen the desktop window. Right-click the tray icon and choose **Exit** to stop the application.

## 2. System architecture

Each device runs its own complete LanMessenger instance. Its interface talks to its local Go backend over a loopback-only HTTP server. The Go backend handles discovery, identity, authorization, direct peer communication, and disk storage. The following example shows two Windows PCs.

```mermaid
flowchart TD
    subgraph PCA["PC A: OFFICE-PC"]
        direction TB
        UIA[Desktop window / WebView2]
        TrayA[Windows tray and notifications]
        APIA["Local UI API<br/>127.0.0.1:assigned port"]
        CoreA[Go LAN backend]
        DataA["Local storage<br/>state.json, identity.pem, media files"]
        UIA <-->|Local HTTP and token| APIA
        TrayA <--> CoreA
        APIA <--> CoreA
        CoreA <--> DataA
    end
    Network["Directly connected LAN<br/>UDP 47322 discovery<br/>TCP 47321 TLS peer traffic"]
    subgraph PCB["PC B: LAPTOP"]
        direction TB
        UIB[Desktop window / WebView2]
        TrayB[Windows tray and notifications]
        APIB["Local UI API<br/>127.0.0.1:assigned port"]
        CoreB[Go LAN backend]
        DataB["Local storage<br/>state.json, identity.pem, media files"]
        UIB <-->|Local HTTP and token| APIB
        TrayB <--> CoreB
        APIB <--> CoreB
        CoreB <--> DataB
    end
    CoreA <--> Network
    Network <--> CoreB
```

Each computer independently stores its history, preferences, identities, trust decisions, and file copies. A shared router or switch supplies LAN connectivity. The app uses no central chat server, cloud account, relay, or external messaging service.

### Application startup and lifecycle

```mermaid
flowchart TD
    Launch[Launch executable] --> Port{TCP 47321 available?}
    Port -->|No| Existing{Existing local instance verified?}
    Existing -->|Yes| Reopen[Reopen existing window or keep background instance]
    Existing -->|No| Error[Display port-in-use error]
    Port -->|Yes| Load[Load local settings, history and device identity]
    Load --> Prune[Apply configured history retention]
    Prune --> Services[Start TLS listener and UDP discovery]
    Services --> Startup[Register Windows sign-in startup if enabled]
    Startup --> LocalUI[Start loopback UI server]
    LocalUI --> Tray[Create tray icon]
    Tray --> Mode{Background launch?}
    Mode -->|No| Window[Initialize WebView2 and open desktop window]
    Mode -->|Yes| Running[Continue receiving in tray]
    Window -->|Close window| Running
    Running -->|Open from tray| Window
    Running -->|Exit from tray| Stop[Close listeners and stop application]
    Window -->|Exit from tray| Stop
```

On Windows, startup registration uses the current user's `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` entry named `LanMessenger` and launches the app with `--background` and its configured data directory. This starts the messenger after user sign-in. The desktop renderer is initialized lazily when the user opens the window.

The app uses its fixed LAN listening port to avoid running duplicate LAN instances on the same computer. Launching the executable again verifies the existing app's local API and requests that its window open.

## 3. Device discovery and identity

### Automatic discovery

1. The Go backend enumerates active, non-loopback network interfaces with private or IPv4 link-local addresses.
2. Every five seconds, it sends a small UDP discovery announcement to each eligible interface's directed broadcast address on port `47322`.
3. The announcement includes the protocol version, hostname, and the device's public-key fingerprint. The receiver learns the IP from the datagram source. It sends a direct presence reply to that LAN address on port `47322` at most once every 15 seconds per address. Replies never trigger further replies. This helps when Wi-Fi broadcasts work in only one direction.
4. A device is considered online for 25 seconds after its last announcement, successful identity lookup, or incoming connection request. Saved peers and hostname favorites remain in the interface when offline.
5. The desktop UI refreshes its device list and selected conversation approximately every two seconds.

Discovery announcements are unauthenticated presence hints. Text and file contents are delivered through the TLS peer connection. The device's private key stays in its local identity file.

### Manual discovery and favorites

**Add a device → IP address** performs a direct TLS request to the other computer's `/identity` endpoint. The returned fingerprint must match the certificate presented by that computer. The app then displays the discovered device for connection approval.

**Add a device → Save a favorite hostname** registers a hostname in the local settings. When the hostname appears in discovery, the app matches it case-insensitively and marks the device as a favorite. Saved hostnames work even when a computer's IP address changes. Favorites use discovery rather than a DNS lookup.

### Persistent device identity

On first launch, LanMessenger generates an Ed25519 private/public key pair and a self-signed identity certificate. The device ID is the SHA-256 fingerprint of its public key. The identity is saved in `identity.pem` and reused on later launches.

The hostname is the default device label. Local nicknames and trust decisions are bound to the cryptographic fingerprint. A computer with the same hostname and a newly generated key appears as a different identity and requires its own approval. For an initial connection, compare the fingerprint shown in **Device details** with the fingerprint on the other computer's **Settings → This device** screen to independently verify the peer.

## 4. Connection handshake and approval

Device discovery makes a peer visible. Sending messages or attachments requires the recipient's saved approval. LanMessenger uses mutually authenticated TLS 1.3 for the peer lookup, connection request, status polling, and delivery endpoints. Each connection requires both peers to present an identity certificate, and the client checks the expected peer fingerprint.

```mermaid
sequenceDiagram
    actor Alice as User on PC A
    participant A as PC A backend
    participant B as PC B backend
    actor Bob as User on PC B
    A-->>B: UDP presence announcement
    B-->>A: UDP presence announcement
    Alice->>A: Select B and request connection
    A->>B: GET /identity over mutual TLS
    B-->>A: Hostname and certificate fingerprint
    A->>A: Verify B and save local approval for replies
    A->>B: POST /hello with A identity
    B->>B: Verify A fingerprint and save pending request
    B-->>A: status = pending
    B-->>Bob: Show connection request and notification
    alt Bob accepts
        Bob->>B: Accept request
        B->>B: Persist A as trusted
        A->>B: GET /status during status refresh
        B-->>A: status = trusted
        A-->>Alice: Conversation enabled
    else Bob blocks
        Bob->>B: Block request
        B->>B: Persist A as blocked
        A->>B: GET /status during status refresh
        B-->>A: status = blocked
        A-->>Alice: Connection declined
    end
```

The initiating user explicitly authorizes the selected peer to send replies. The receiving user then decides whether to authorize the initiator. Each computer stores its own decision and can independently block a peer later. For trusted peers that are currently discovered, LanMessenger checks the remote approval status approximately every six seconds. **Refresh request** can also resend a connection request and obtain the recipient's current decision.

| Peer state | Meaning |
| --- | --- |
| Discovered | A device is visible and can be selected for a connection request. |
| Pending | An incoming connection request needs the local user's decision. |
| Trusted | Incoming messages and attachments from that fingerprint are authorized. |
| Blocked | Incoming delivery from that fingerprint is rejected. The user can unblock it and review the request again. |
| Awaiting their approval | The local device has requested a connection and the remote peer has yet to grant permission. |

Both message and file handlers check local trust at the receiver before processing incoming content. A repeated connection request preserves an existing saved decision. The recipient can change that decision through the interface.

## 5. Sending and receiving content

### Text and emojis

Text messages support Unicode, including emojis, and have a maximum payload of 64 KiB of UTF-8 text. The sender's local backend generates a random message ID and sends the content directly to the receiving peer over TLS.

```mermaid
sequenceDiagram
    actor Alice as Sender
    participant A as Sender Go backend
    participant B as Receiver Go backend
    actor Bob as Recipient
    Alice->>A: Send using local UI API /api/send
    A->>A: Validate text and peer address
    A->>B: POST /message over mutual TLS
    B->>B: Verify identity, trust and message format
    alt Authorized and valid
        B->>B: Commit incoming message to history
        B-->>Bob: Notify and display on next UI refresh
        B-->>A: HTTP 200, received = true
        A->>A: Commit outgoing message to history
        A-->>Alice: Show delivered message
    else Rejected or transfer failed
        B-->>A: Error response when available
        A-->>Alice: Show delivery failure
    end
```

The **Delivered** label means the recipient's backend acknowledged the message after committing it locally. It represents delivery to the application, and user viewing is independent. The recipient uses its local receive time for the incoming history entry.

Delivery requires the other instance to be reachable. If delivery fails, the application displays the error so the sender can retry. There is no central offline queue or automatic delivery when the recipient returns. The receiver deduplicates repeated message IDs within the same conversation and direction.

### Files, GIFs, images, video and audio

Attachments are transferred directly as byte streams. The sender and receiver each enforce their configured maximum file size.

```mermaid
flowchart TD
    Select[Select or drag a local file into chat] --> SenderCheck{Sender allows file size and peer?}
    SenderCheck -->|No| SenderReject[Show error]
    SenderCheck -->|Yes| LocalCopy[Stream file to sender's media folder]
    LocalCopy --> Request[Send metadata and file bytes over TLS]
    Request --> ReceiverCheck{Receiver trusts sender and permits size?}
    ReceiverCheck -->|No| ReceiverReject[Reject request and remove sender's unsuccessful copy]
    ReceiverCheck -->|Yes| Save[Sanitize filename and stream to receiver's media folder]
    Save --> Complete{Complete file matches declared length?}
    Complete -->|No| Cleanup[Remove incomplete copy and return error]
    Complete -->|Yes| History[Commit attachment metadata and local path to history]
    History --> Ack[Return successful acknowledgment]
    Ack --> SentHistory[Commit sender's outgoing attachment history]
    SentHistory --> View[Show attachment in both conversations]
```

The file protocol uses an HTTP `POST /file` request over mutual TLS. The request contains the raw bytes and a base64url-encoded JSON metadata header named `X-Lan-File`. Metadata includes the message ID, sanitized filename, and file size. The receiver verifies `Content-Length` against the declared size, applies its own file limit, writes a uniquely named file, and commits the history entry before acknowledging delivery.

- The saved filename includes a random prefix to avoid overwriting existing files. Directory components and unsafe filename characters are removed or sanitized.
- The sender stores a separate local copy in its media folder, and the recipient stores a copy in its own media folder. The original selected source file stays in its original location.
- The app detects media type from the first bytes of the saved file. Supported passive images, GIFs, audio, and video can be previewed inside the conversation. Other file types are available as downloads.
- Incomplete transfers are cleaned up on handled errors. The receiver also removes duplicated attachment copies when the message ID already exists.
- The sender's local attachment copy is removed when its delivery operation returns an error.
- Media selection is local, including animated GIFs. GIF search and file transfer require no online content service.

## 6. Local storage and retention

### Storage layout on Windows

The default data directory is `%LOCALAPPDATA%\LanMessenger\`. Each computer and Windows user has its own data directory.

| File or folder | Purpose |
| --- | --- |
| `state.json` | Settings, hostname favorites, peer identities and approval states, and sent/received message records. Attachments are represented by metadata and their local file paths. |
| `identity.pem` | Persistent device certificate and private key used for TLS identity. Keep this file private and preserve it when upgrading. |
| `instance` | Temporary local UI address and session token for opening the running instance. The file is removed on normal exit. |
| `WebView2\` | Local profile and runtime data for the embedded Windows renderer. |
| `%USERPROFILE%\Downloads\LanMessenger\` | Default storage folder for sent attachment copies and received files. Can be changed in Settings. |

`state.json` is written through a temporary file and replacement operation under a store lock. A failed state write restores the previous in-memory state. Local history and attachment files are regular files on the computer's disk. TLS protects transfers in transit. Windows user permissions and any configured disk encryption determine protection of stored files.

### Message retention

```mermaid
flowchart TD
    Trigger[Startup, hourly maintenance or Save settings] --> Policy{Retention days greater than zero?}
    Policy -->|No: 0| Forever[Keep all history entries]
    Policy -->|Yes| Cutoff[Calculate local cutoff date]
    Cutoff --> Filter{Message older than cutoff?}
    Filter -->|Yes| Expire[Remove message entry and attachment reference from history]
    Filter -->|No| Keep[Keep message entry]
    Expire --> Save[Persist remaining history]
    Keep --> Save
    Save --> Media[Saved attachment files remain in their media folders]
```

The default retention is **0 days**, meaning history is kept indefinitely. Enter a positive number of days to expire old message records. The policy is applied when the app starts, when settings are saved, and every hour while it runs. Reducing retention prompts for confirmation because expired history is removed locally.

Retention removes the message and attachment history entry. The actual attachment files remain in their saved folders. Changing the media directory affects future transfers, while existing history entries retain their original file paths. If a file is deleted externally, its history entry can remain but its preview or download becomes unavailable.

### Settings reference

| Setting | Default | Behavior |
| --- | --- | --- |
| Start with Windows | Enabled | Registers or removes per-user Windows startup. |
| Message notifications | Enabled | Displays incoming connection requests and message/file notifications through the tray. |
| Appearance | System | Follows the operating system theme, or choose Light or Dark. |
| Keep message history | 0 days | Forever, or a retention period from 1 to 36,500 days. |
| File size limit | 100 MB | Applies to sending and receiving individual attachments. Configurable from 1 to 2,048 MB (using 1,024 × 1,024 bytes per MB internally). |
| Media and file folder | Downloads/LanMessenger | An absolute local folder for sent and received file copies. |
| Add firewall exceptions | Run on demand | Prompts for Windows administrator approval and adds local-subnet rules for the executable. |

To change a setting, open **Settings**, edit the value, and choose **Save settings**. Use **Open** beside the media folder field to access the current saved media location.

## 7. Network boundaries and firewall

LanMessenger is designed for direct application traffic within the local network. Device connections use numeric private or IPv4 link-local addresses that belong to a directly attached interface subnet. The backend validates outgoing destinations before dialing and checks the remote address against the receiving interface subnet before processing incoming TCP connections.

```mermaid
flowchart TD
    R[Remote connection or discovery datagram] --> IPv4{Private or link-local IPv4?}
    IPv4 -->|No| Reject[Reject]
    IPv4 -->|Yes| Subnet{Directly attached eligible subnet?}
    Subnet -->|No| Reject
    Subnet -->|Yes| Kind{Traffic type}
    Kind -->|UDP discovery| Presence[Validate announcement and update presence]
    Kind -->|TCP peer request| TLS{Valid TLS identity?}
    TLS -->|No| Reject
    TLS -->|Yes| Endpoint{Endpoint type}
    Endpoint -->|Identity, hello or status| Handshake[Process device identity or approval exchange]
    Endpoint -->|Message or file| Approval{Sender fingerprint trusted?}
    Approval -->|No| Reject
    Approval -->|Yes| Delivery[Validate content and commit local delivery]
```

Eligible IPv4 address ranges are `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, and IPv4 link-local `169.254.0.0/16`, subject to the directly attached subnet check. Public Internet IP addresses, private addresses outside the attached subnet, and hostnames supplied as network addresses are rejected. Device connections use direct numeric IP dialing with proxies and redirects disabled.

### Ports and protocols

| Traffic | Address / port | Protocol | Purpose |
| --- | --- | --- | --- |
| Device discovery | Directed LAN broadcast and local replies, UDP 47322 | JSON datagrams | Announces hostname, public-key fingerprint and protocol version. |
| Peer communication | TCP 47321, IPv4 listener with subnet filtering | HTTPS with mutual TLS 1.3 | Identity verification, approval requests, status, text, and file delivery. |
| Desktop and Android UI | `127.0.0.1`, dynamically assigned port | Local HTTP | Embedded UI assets, chat state, settings, attachment upload and preview. |

The LAN identity certificate is self-signed. The client verifies the certificate signature and validity and checks the expected fingerprint, and the recipient checks the sender's fingerprint against its saved approval. The initial trust decision is the user's approval of the presented identity. Independently comparing fingerprints verifies a first connection before approval.

The UI API binds to loopback and uses a randomly generated session token for authenticated requests. Its host and origin checks prevent ordinary network access to the API, and the embedded renderer permits content requests to the exact local UI origin. Embedded HTML, CSS, JavaScript and icons are shipped with the executable.

The authenticated local `POST /api/open-link` endpoint validates HTTP and HTTPS addresses before asking the operating system to open the default browser. Pasted links remain plain text in history and travel as ordinary chat messages. The app performs no page fetch or preview for these links.

### Peer protocol endpoints

All five peer endpoints require TLS client identity authentication. The two delivery endpoints also require a trusted sender fingerprint at the receiver.

| Method and endpoint | Request | Result |
| --- | --- | --- |
| `GET /identity` | Device certificate | Receiver's hostname and fingerprint. Used to establish the identity of a candidate device. |
| `POST /hello` | Sender identity JSON | Creates a pending request for a new fingerprint or returns its existing approval status. |
| `GET /status` | Device certificate | Receiver's saved approval status for the caller. |
| `POST /message` | Message ID and UTF-8 text in JSON | Acknowledgment after the incoming history entry is committed. |
| `POST /file` | Metadata in `X-Lan-File` and raw file bytes | Acknowledgment after the file and its history entry are saved. |

The local desktop uses a separate API on its dynamically assigned loopback port. The `/api/state` and `/api/messages` routes provide device and conversation state, `/api/lookup` and `/api/connect` coordinate peer connections, `/api/decision` manages approval, `/api/send` and `/api/upload` initiate delivery, and `/api/media` serves authorized local attachment content. The remaining local endpoints manage favorites, settings, firewall configuration and opening the media folder.

### Windows firewall rules

The firewall setup runs an elevated helper after the user approves the UAC dialog. It creates four program-specific allow rules, scoped to `LocalSubnet` and all Windows network profiles.

| Rule | Direction | Port constraint |
| --- | --- | --- |
| LanMessenger TCP in | Inbound | Local TCP 47321 |
| LanMessenger TCP out | Outbound | Remote TCP 47321 |
| LanMessenger UDP in | Inbound | Local UDP 47322 |
| LanMessenger UDP out | Outbound | Remote UDP 47322 |

The app also enforces its own subnet and trust checks independently of those firewall rules. If the executable is moved to a different path, run the firewall setup for its new location.

## 8. Troubleshooting

| Symptom | What to check |
| --- | --- |
| Other device is missing from the list | Confirm both instances are running, both computers have eligible IP addresses on the same subnet, and UDP 47322 is allowed on both PCs. Try manual IP discovery. |
| Discovery works but connection fails | Confirm TCP 47321 is allowed on each PC and the displayed address is reachable. Guest Wi-Fi networks or access-point client isolation can prevent direct communication between computers. |
| Waiting for approval | Open the incoming request on the recipient PC and accept it. Use **Refresh request** on the sender if the decision has changed. |
| Connection declined or blocked | Review the saved decision in the recipient's **Device details**. Unblock the device and review its request if appropriate. |
| Device identity changed | Compare the new fingerprint on both computers. A fresh identity requires a new approval. |
| File transfer fails | Check both devices' file limits, available storage, media folder permissions and network connection. |
| Previous attachment preview is unavailable | Check its original media folder. Changing the folder affects future transfers; externally moved or deleted files can become unavailable to history. |
| Desktop window cannot initialize | Verify the Microsoft WebView2 Runtime is installed locally. LanMessenger does not install the runtime automatically. |
| Port already in use | Check for a running LanMessenger instance in the tray or another process using TCP 47321 or UDP 47322. |
| App does not open at Windows sign-in | Check **Start with Windows** in settings and keep the executable at the registered path. |

Useful Windows diagnostics, using the other computer's actual displayed IP address:

```powershell
ipconfig
Test-NetConnection -ComputerName 192.168.1.42 -Port 47321
Get-NetFirewallRule -DisplayName 'LanMessenger*' | Format-Table DisplayName, Enabled, Direction, Action
```

`Test-NetConnection` checks TCP reachability. LanMessenger performs its TLS identity and approval exchange when you subsequently connect in the app.

## 9. Building from source

Go 1.23 or later is required. The messaging backend uses the Go standard library. Windows desktop integration uses the Go WebView2 bindings and Windows system APIs. The Windows executable requires a locally installed [Microsoft WebView2 Runtime](https://developer.microsoft.com/en-us/microsoft-edge/webview2/).

The distributed executables are accompanied by [third-party license notices](dist/THIRD_PARTY_NOTICES.txt).

### Build all distributions on Windows

Double-click [build-dist.cmd](build-dist.cmd) or run it from the repository root in PowerShell.

```powershell
.\build-dist.cmd
```

Install Go on your PATH and the [Android build tools](#build-android-in-powershell) first. The script looks for Android Studio's bundled JDK and the Android SDK in their standard Windows locations. Set `JAVA_HOME` and `ANDROID_HOME` for custom installations.

The script uses your existing Android signing key in `%USERPROFILE%\.android\LanMessenger`. For a **new installation only**, use `.\build-dist.cmd -CreateKey` once. To update an existing installation, use its original key.

The script runs Go tests, Go vet and Android lint, builds both Windows executables, then signs and checks the APK. It stages everything before updating these files in `dist\` and leaves other files alone.

| Output | Contents |
| --- | --- |
| `LanMessenger.exe` | Windows x64 |
| `LanMessenger-arm64.exe` | Windows ARM64 |
| `LanMessenger.apk` | Signed Android release for ARM64 and x86-64 |
| `THIRD_PARTY_NOTICES.txt` | Copy of the [license notices](THIRD_PARTY_NOTICES.txt) |
| `SHA256SUMS.txt` | SHA-256 checksums of the four files above |

The default Android version is `1.0.2`. Use `.\build-dist.cmd -Version 1.0.3` to set a higher version for one build. Add `-Offline` to use cached Go modules and Gradle dependencies once the Gradle wrapper and SDK are installed. The script does not publish releases.

If LanMessenger is running, exit it from the tray and reopen it to use the new executable. Windows may keep the old executable locked. Once the app exits, you can remove the temporary folder identified in the build warning.

### Build Windows executables in PowerShell

```powershell
go test ./...
go vet ./...

$env:GOOS = "windows"
$env:GOARCH = "amd64"
go build -trimpath -ldflags '-H=windowsgui -s -w' -o dist\LanMessenger.exe .

$env:GOARCH = "arm64"
go build -trimpath -ldflags '-H=windowsgui -s -w' -o dist\LanMessenger-arm64.exe .

Remove-Item Env:GOARCH
Remove-Item Env:GOOS
```

Windows executable icons are embedded through `rsrc_windows_amd64.syso` and `rsrc_windows_arm64.syso`, which are selected automatically by Go for the target architecture. To regenerate these resource files after updating `winres/icon.png`, run:

```powershell
go run github.com/tc-hib/go-winres@v0.3.3 simply --icon winres/icon.png --arch amd64,arm64 --manifest none --out rsrc
```

### Build Android in PowerShell

Install Go, a recent JDK (tested with JDK 25), Android SDK platform 37, Build Tools 36.1.0 and NDK 28.2.13676358. Set `JAVA_HOME` and `ANDROID_HOME` and put Go on the path. Open the [android](android/) directory in Android Studio or use the Gradle wrapper. The first build may download build dependencies. With the tools and dependencies cached, add `--offline` to Gradle.

```powershell
Set-Location android
.\gradlew.bat assembleDebug lintDebug
.\gradlew.bat assembleRelease
```

Gradle compiles the Go engine for ARM64 and x86-64, packages both native libraries with the Kotlin UI host, and copies the launcher icon from `winres/icon.png`. The debug APK is in `android/build/outputs/apk/debug/`. The unsigned release APK is in `android/build/outputs/apk/release/`.

For a separate distribution, run `.\sign.ps1 -CreateKey` once on Windows to generate a new private signing identity. For updates, build with a higher version using a command such as `.\gradlew.bat assembleRelease "-PreleaseVersion=1.2.3"`, then run `.\sign.ps1` with the original identity. This signs and verifies the file before copying it to `dist/LanMessenger.apk`. Debug builds and independently signed APKs cannot replace a differently signed installation.

The script keeps `release.p12` and a Windows user-encrypted password file under `%USERPROFILE%\.android\LanMessenger`, outside the repository. Keep a secure backup of the key and its password. The encrypted password file depends on the original Windows profile. Never commit signing credentials.

### Other platforms

The Go messaging backend and local web UI also build on Linux and macOS with `go build -trimpath -ldflags="-s -w" .`. On those platforms, launch the executable from a terminal and leave it running. They use the local browser UI. Windows-specific native desktop, tray, firewall, and startup integration are available on Windows.

### Launch arguments

| Argument | Purpose |
| --- | --- |
| `--background` | Start in the tray without opening the Windows desktop window. |
| `--no-startup` | Skip updating Windows startup registration for this launch. |
| `--data-dir <absolute local path>` | Use a different local data folder, for example for isolated testing. |

### Source layout

| File or folder | Responsibility |
| --- | --- |
| [`main.go`](main.go) | Application startup, single-instance coordination, services and retention schedule. |
| [`lan.go`](lan.go) | Device discovery, network boundaries, TLS identity, handshake and peer delivery. |
| [`store.go`](store.go) | Persistent settings, favorites, peer approvals, message history and retention. |
| [`attachments.go`](attachments.go) | Filename safety, streaming file storage and media type detection. |
| [`webui.go`](webui.go) | Authenticated local HTTP API and embedded UI assets. |
| [`desktop_windows.go`](desktop_windows.go) | Native resizable desktop window, embedded WebView2, local-resource restriction and title-bar appearance. |
| [`platform_windows.go`](platform_windows.go) | System tray, startup registry entry, notifications and firewall helper. |
| [`platform_other.go`](platform_other.go) | Linux/macOS launch and local browser interface. |
| [`platform_android.go`](platform_android.go), [`bridge_android.c`](bridge_android.c) | Go service lifecycle, Android socket binding and local JNI events. |
| [`android/`](android/) | Kotlin activity, local notifications, boot receiver, network monitoring, file storage and APK build. |
| [`web/`](web/) | Chat and settings HTML, CSS, JavaScript, themes and icons. |
| [`winres/`](winres/) | Source raster icon for the Windows executable icon resources. |
| [`lan_test.go`](lan_test.go) and [`desktop_windows_test.go`](desktop_windows_test.go) | Automated checks for LAN address rules, TLS handshake and transfers, local UI access, theme persistence and renderer resource restrictions. |

### Updating an existing installation

Exit the running instance from the tray, replace the executable with the new build, and launch it again. Keep the existing local data directory and identity file so saved history, settings, and trusted-device decisions remain associated with the same identity. Keep the executable path stable to preserve the matching Windows firewall rules and startup registration.

## 10. Publishing a GitHub release

The [release workflow](.github/workflows/release.yml) builds both Windows executables and the Android APK from the tagged source. It runs Go tests, Go vet and Android lint and includes the [license notices](THIRD_PARTY_NOTICES.txt) from the repository root. The app itself has no dependency on GitHub Actions.

**Test without publishing.** Once the workflow is on the default branch, select **Actions → Release distributions → Run workflow**. A manual run produces Windows and unsigned Android build artifacts. It skips signing and publication, even if you select a tag.

### One-time signing setup

Create a GitHub environment named `release` in **Settings → Environments**. Restrict deployments to release tags matching `v*` and limit who can push these tags. Consider requiring approval for the environment. The publishing job needs two [GitHub environment secrets](https://docs.github.com/en/actions/how-tos/write-workflows/choose-what-workflows-do/use-secrets).

| Secret | Value |
| --- | --- |
| `ANDROID_KEYSTORE_BASE64` | Base64 of the original `release.p12` containing the `lanmessenger` alias |
| `ANDROID_KEYSTORE_PASSWORD` | The original password shared by the keystore and key |

To upload these secrets using [GitHub CLI](https://cli.github.com/), sign in with `gh auth login`. From this checkout, verify the target repository printed by `gh repo view` before running the upload commands. Use the Windows account that created the signing identity. These commands send the key and password to GitHub for signing. Keep a separate secure backup.

```powershell
gh repo view --json nameWithOwner --jq .nameWithOwner
```

```powershell
$keys = Join-Path $env:USERPROFILE '.android\LanMessenger'
$password = Get-Content -LiteralPath (Join-Path $keys 'password.dpapi') | ConvertTo-SecureString
[Convert]::ToBase64String([IO.File]::ReadAllBytes((Join-Path $keys 'release.p12'))) |
    gh secret set ANDROID_KEYSTORE_BASE64 --env release
([Net.NetworkCredential]::new('', $password)).Password |
    gh secret set ANDROID_KEYSTORE_PASSWORD --env release
```

### Publish a version

Commit and push the source and workflow together. From the commit you want to release, push a new tag in `vMAJOR.MINOR.PATCH` format. For example, to publish version 1.0.2, run

```powershell
git tag -a v1.0.2 -m "LanMessenger 1.0.2"
git push origin v1.0.2
```

Use increasing versions with no leading zeros. The major component can be 0–2099, and minor and patch can each be 0–999. Gradle converts the tag to the Android version name and an increasing numeric version code.

When both builds pass, the publishing job signs and verifies the APK, checks alignment, computes SHA-256 checksums and [creates a GitHub Release](https://cli.github.com/manual/gh_release_create) with generated notes. Missing credentials or a failed signature check stops publication. After correcting the secrets, rerun the failed job from **Actions**.

Release assets include `LanMessenger.exe`, `LanMessenger-arm64.exe`, `LanMessenger.apk`, `THIRD_PARTY_NOTICES.txt` and `SHA256SUMS.txt`. Compare a downloaded file against the checksum list with `Get-FileHash .\LanMessenger.apk -Algorithm SHA256`.
