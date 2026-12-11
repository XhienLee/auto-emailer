<p align="center"><img src="docs/logo.svg" alt="autoemailer." width="360"></p>

# Auto Emailer

A small program that runs on your own computer. When someone fills in your Google Form, it emails them a reply from your own Gmail address. Your responses and sent emails stay on your computer.

What it does: Google sign-in, adding forms, checking for new responses every 30 seconds, sending replies through Gmail, an activity log with resend, rules for different answers, saved email and PDF templates, optional PDF attachments, and a tray icon so it can stay running in the background.

It is a desktop app with a web page for its screen. The page is served only on your own computer (`127.0.0.1`), and it opens in its own window.

## Download

Tagged releases include ready-to-run builds for Windows (`.zip`), Linux and macOS (`.tar.gz`, Intel and Apple silicon), with a `SHA256SUMS.txt` to check them. The builds are not code-signed, so Windows SmartScreen and macOS Gatekeeper will warn the first time: choose **More info → Run anyway** on Windows, or right-click → **Open** on macOS. Prefer to build it yourself? See below.

## What you need

- Go 1.22 or newer (https://go.dev/dl/)
- A Google account
- Windows, macOS or Linux with a desktop (the sign-in is stored in the system keychain)

## 1. Build and test

To build for Windows, Linux and macOS in one go (no C compiler needed; it works from any of them, including WSL):

```
scripts/build.sh              # everything, into dist/
scripts/build.sh windows      # or: linux, mac
VERSION=v1.0.0 scripts/build.sh
```

Or build just for this computer:

```
go mod tidy          # downloads dependencies and writes go.sum
go vet ./...
go test ./...
go build -o autoemailer ./cmd/autoemailer
```

To build the Windows version from WSL or Linux, without a console window behind the app:

```
GOOS=windows GOARCH=amd64 go build -ldflags "-H=windowsgui" -o autoemailer.exe ./cmd/autoemailer
```

Quit a running copy (tray icon → Quit) before rebuilding, because Windows will not overwrite a program that is running.

`go test` needs no internet and no Google account. It checks the template escaping, email header safety, recipient checks, the send queue, retries, the Google reply parsing (against fake servers) and the local-server security guard.

## 2. Get Google credentials (one time, about 10 minutes)

1. Go to https://console.cloud.google.com and create a project.
2. APIs & Services → Library: enable **Gmail API** and **Google Forms API**. If you will use the "From Google Slides" PDF option, also enable **Google Drive API** and **Google Slides API**.
3. APIs & Services → OAuth consent screen: choose **External**, fill in the app name and your email, then add these scopes:
   - `.../auth/gmail.send`
   - `.../auth/forms.body.readonly`
   - `.../auth/forms.responses.readonly`

   For the Slides PDF option, the app asks for Drive access later, when you choose that option, so you do not need to add Drive scopes here. It asks only for `.../auth/drive.file` (files the app made itself). Full `.../auth/drive` is asked for only if you turn on the Advanced "use a deck I already have" link.

   Leave the app in **Testing** and add your own Google address under **Test users**.
4. APIs & Services → Credentials → Create credentials → OAuth client ID → Application type **Desktop app**. Copy the client ID and client secret.

While the app is in Testing mode, Google makes sign-ins expire after 7 days and allows 100 test users. Publishing and verifying the app removes both limits (a later phase).

## 3. Run it

The easiest way: just run the app (below) and follow **Set up Google access** on the first page. It has links to each Google page you need and two boxes to paste the Client ID and Client secret into. They are saved on this computer (the secret in your system's password vault), so no terminal commands are needed. The environment variables and build options below still work, and when they are used the app does not offer to change the credentials.

Windows (PowerShell):
```
$env:AUTOEMAILER_GOOGLE_CLIENT_ID="your-id.apps.googleusercontent.com"
$env:AUTOEMAILER_GOOGLE_CLIENT_SECRET="your-secret"
.\autoemailer.exe
```

macOS / Linux:
```
export AUTOEMAILER_GOOGLE_CLIENT_ID="your-id.apps.googleusercontent.com"
export AUTOEMAILER_GOOGLE_CLIENT_SECRET="your-secret"
./autoemailer
```

The app opens in its own window and puts an icon in the system tray. Closing the window leaves it running, so replies keep going out; choose **Quit** from the tray icon to stop it. If you started it from a terminal, closing the terminal stops it too. The address it is using is printed as `Open:`, and it works in any browser.

To bake the credentials into the build instead of using environment variables:
```
go build -ldflags "-X autoemailer/internal/config.DefaultClientID=YOUR_ID -X autoemailer/internal/config.DefaultClientSecret=YOUR_SECRET" -o autoemailer ./cmd/autoemailer
```

## 4. First use

1. Click **Sign in with Google**. A new tab opens. Tick **every** permission box, approve, and close the tab.
2. Open your form in Google Forms for editing and copy the address from the browser (it contains `/edit`). Paste it under **Add your first form**. Public "fill in" links do not work: Google gives them a different id.
3. Choose the question that holds the email address, write the subject and message, and use the **Insert a field** buttons to drop in answers. You can also start from a saved email (see Templates).
4. Press **Save**, then **Send test to me**. The test goes only to your own address.
5. Fill in your own form. Within about 30 seconds (or press **Check for new responses now**) the reply is sent and appears under Activity.

Only responses submitted after you add the form are emailed. Older ones are never touched.

## Files and folders

- Data: `%AppData%\AutoEmailer` (Windows), `~/Library/Application Support/AutoEmailer` (macOS), `~/.config/AutoEmailer` (Linux), or the folder given with `--data-dir`.
  - `data.db`: forms, responses, the send log
  - `sent/YYYY-MM/<id>.eml`: a copy of each email that was sent
- The Google sign-in is kept in your operating system's keychain, not in these files.

## Options

```
autoemailer --data-dir D:\mail-data     # keep data somewhere else
autoemailer --poll 60                   # check Google every 60 seconds (default 30, minimum 10)
autoemailer --browser                   # open in your normal browser, not the app window
autoemailer --no-browser                # print the address, open nothing
autoemailer --no-tray                   # no tray icon
autoemailer --version
```

## Troubleshooting

- **"This build has no Google credentials"**: set the two environment variables in step 3.
- **Sign-in says to tick every box**: Google lets people untick permissions. Sign in again and keep all boxes ticked.
- **"Google sign-in expired"**: press **Reconnect Google**. In Testing mode this happens every 7 days.
- **"Could not save sign-in"**: the system keychain refused. On Linux you need a running Secret Service (GNOME Keyring or KWallet).
- **Form not found / not allowed**: the signed-in Google account must be able to edit that form.
- **An email is Failed with "The app closed while sending"**: the app was stopped mid-send, so it cannot know whether Gmail sent it. Check your Gmail Sent folder, then press **Resend** only if it is missing.

## First-run wizard

On first launch (or from Forms → Guided setup) Auto Emailer walks you through four steps: connect Google, pick your form, write the email, then send yourself a test and turn it on. A newly added form stays switched off until you finish the last step, so nobody is emailed by accident.

## Fonts

Bricolage Grotesque and Figtree (SIL Open Font License 1.1, from Google Fonts) are bundled in `web/fonts/` so the app makes no outside requests.

## Pages

- **Activity**: every reply sent, failed or skipped, with Resend, Fix address and Export CSV. "Fix address" (on failed or skipped emails) lets you type the right address and send that email again. The answer on the form is not changed, only that one email uses the new address, and Activity keeps a note of the old one. An email that was already sent can never be redirected or sent twice.
- **Forms**: each form's main email.
- **Rules**: send a different email depending on an answer ("If Plan is Premium, send the VIP email"). Rules run top to bottom and the first match wins. Anyone who matches none gets the form's main email.
- **Health**: four self-checks (Google sign-in, reading your form, sending email, saved data) with 90-day uptime bars, recent problems, and optional email alerts. A check is marked down only after several failures in a row.
- **Templates**: saved emails and saved PDF designs to reuse on any form. See "Templates" below.
- **PDF attachment** (on each form): every reply can carry a PDF with the person's answers filled in. Pick one of four ways to make it. See "PDF attachments" below.
- **Plugins** (for developers): small scripts in a sandbox. See below.

## Plugins

A plugin is JavaScript with a first line that lists what it may do, and one or more hook functions:

```js
// permissions: read:answers, modify:email, attach, net:hooks.slack.com
function beforeSend(ctx) {
  ctx.email.subject = "Welcome, " + ctx.answers.Name;
  ctx.email.attach("welcome.txt", "Hello " + ctx.answers.Name);
}
function afterSend(ctx) {
  http.post("https://hooks.slack.com/services/...", { text: ctx.answers.Name + " signed up" });
}
```

Hooks: `onResponse`, `beforeSend`, `afterSend`. Permissions: `read:answers`, `modify:email` (subject and message only), `attach` (text files up to 1 MB, 5 per email), `net:domain.com` (HTTPS POST to that exact domain).

What keeps this safe:
- The plugin runs in a bare JavaScript engine with no files, no environment and no Google sign-in.
- A plugin can never change who an email is sent to.
- Each run stops after 2 seconds. A plugin that fails never blocks an email and its changes are dropped.
- Network calls go only to the approved domains, over HTTPS, never to this computer or private addresses.
- Nothing runs until you read the code and approve it. Approval is tied to the code's SHA-256 fingerprint, so any edit removes it.
- A plugin can still use up memory, and you are trusting whatever code you approve to see the answers you gave it permission to read.

## Templates

The **Templates** page has two tabs. Anywhere you see `{{Name}}`, the person's answer for that question is put in when the email or PDF is made.

### Emails
Write a subject and message once, then on any form press **Start from a saved email** (above the subject) to copy it in. Or write an email on a form and press **Save as template**. Applying a template copies the text, so editing a template later does not change forms that already used it. If a template mentions a field the form has no question for, it is refused with a message instead of being applied.

### PDFs
See "PDF templates" below. They are separate from a form's own design, a PowerPoint file and Google Slides.

## PDF attachments

On each form, "PDF attachment" lets every reply carry a PDF with that person's answers filled in. There is one PDF setting per form (four ways to make it: design it here, a saved template, a PowerPoint file, or Google Slides): choose a card, fill it in, and turn on "Attach a PDF to each reply". **Design it here** is chosen first. Switching cards never loses what you set up on another card; only the card you turn on is used. Anywhere you type `{{Name}}` (any question's title) the person's answer goes in, including in the file name. "Send test to me" sends a real PDF to your own address.

If the PDF cannot be made, the email is **not** sent without it. It is marked failed in Activity so you can Resend it.

### Design it here
Edit a small page in the app: file name, title, text, footer, colour and an optional logo. It is printed by Google Chrome or Microsoft Edge, which must be installed on the computer running Auto Emailer. Printing runs headless with the network blocked and a strict content policy, so nothing is fetched and no script can run. Answers are escaped before they are placed on the page. Answers never leave this computer.

### From a PowerPoint file
Upload a .pptx. Anywhere a slide says `{{Name}}`, each person's answer is put in before the file is turned into a PDF.

- **LibreOffice is required** (free, about 350 MB). Auto Emailer looks for it itself. If it is missing, the page offers two ways:
  - **Download it for me** (Windows and Mac): after you agree, the app downloads the official release from libreoffice.org into its own `office` folder inside the data folder, checks it against the checksum LibreOffice publishes, and unpacks it there. Nothing is installed system-wide, no administrator rights are needed, and "Remove it" deletes the folder. Nothing is downloaded until you press the button and confirm.
  - **Install it yourself** (and on Linux): a download link and the install command for your system, then "Check again". A LibreOffice you installed yourself is always used first.
- **Fonts and layout:** LibreOffice draws slides slightly differently from PowerPoint, and uses a similar font if yours is not installed on this computer.
- **Safe by design:** the file must be a plain .pptx (macros are refused), is limited to 15 MB, and answers are escaped, cleaned and cut to 500 characters before going in. Conversion runs with its own private settings folder and is stopped after 90 seconds.
- **Names split by formatting:** a placeholder is found even if PowerPoint split it into pieces. The filled paragraph takes the formatting of its first piece.
- Made on this computer, so answers never leave it.

### From Google Slides
Design the page in Google Slides, in your own Google Drive.

- **Permission:** the app asks only for Google's narrow "files this app made" permission (`drive.file`). It can create or import one Slides file for the form, and can see only files it made itself, never the rest of your Drive. Because each person uses their own Google credentials (step 2), Google does not need to review anything.
- **Create my Slides template** makes a starter deck in your Drive. **Import my PowerPoint into Google Slides** uploads a .pptx and lets Google convert it (some effects may change). Either way you edit it in Google Slides with "Open in Google Slides".
- For each reply the app copies your template, fills in the answers, saves a PDF, and deletes the copy. Your template is never changed.
- Answers do go to Google for this option (it is where the copy is made), which is the trade-off against the two options above.
- **Advanced (turn on "Show developer features"):** use a deck you already have by pasting its link. This needs full Drive access, which Google treats as sensitive. It works for your own use, but if you share one app build with other people, Google will want to review it first.

## Desktop behaviour

- Opens in its own app window (Chrome or Edge, no address bar). It still runs on `127.0.0.1`, so the printed address works in any browser. Use `-browser` to open the normal browser instead, `-no-browser` to open nothing.
- A tray icon (Windows and Linux) with Open, Open in browser and Quit. Without a tray service, such as WSL, it carries on without one. Use `-no-tray` to turn it off.
- The tray menu has **Always use my browser**. Turn it on and the app opens in your normal browser (with your own tabs and sign-ins) instead of its own window. The choice is remembered.
- Starting it a second time reopens the running copy instead of starting another.

## PDF templates

The **Templates → PDFs** tab keeps PDF designs you make once (name, file name, title, text, colour, logo). On any form, under PDF attachment, choose **From a saved template** and pick one. This is separate from a form's own design, a PowerPoint file and Google Slides. Every `{{field}}` in a template must be a question on the form that uses it, and the app checks this when you pick it and when you edit it. A template that forms are using cannot be deleted.

## Releasing

Push a version tag and GitHub builds and publishes the downloads:

```
git tag v1.0.0
git push origin v1.0.0
```

`.github/workflows/release.yml` runs the tests, runs `scripts/build.sh` and attaches the Windows, Linux and macOS files plus checksums to a new GitHub release. Nothing is built or published until a tag is pushed.

## Trying it out

`docs/sample-form.gs` is a Google Apps Script that makes a sample form (with an Email question) and a few fake responses in your own account. Steps are at the top of the file.

## Automatic checks

```
go vet ./... && go test -race ./...      # unit tests
node scripts/smoke.js ./autoemailer      # opens the real UI in a headless browser, fails on any error
```

`cmd/autoemailer/e2e_test.go` runs the real app against a fake Google (`internal/fakegoogle`): sign in, add a form, receive a response, check the reply email, disconnect. No internet, account or real email is involved. Drive and Slides are not imitated.

To try the app by hand with no Google account:

```
go run ./cmd/fakegoogle                                   # prints an address and a sample form id
AUTOEMAILER_FAKE_GOOGLE=http://127.0.0.1:PORT go run ./cmd/autoemailer
```

This test mode only accepts a 127.0.0.1 address and keeps the sign-in in memory, so it can never reach Google or your keychain.

`cmd/autoemailer/e2e_pdf_test.go` checks real PDFs (a form's own design and saved templates) with Chrome or Edge, and skips itself where there is none. The PowerPoint (LibreOffice) and Google Slides options are not covered by automatic tests: try them once by hand.

GitHub Actions (`.github/workflows/ci.yml`) runs the unit tests, the browser smoke test and a Windows build on every push.

## License

GNU Affero General Public License v3.0. See [LICENSE](LICENSE).
