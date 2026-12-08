# Auto Emailer (Phase 1)

A small program that runs on your own computer. When someone fills in your Google Form, it emails them a reply from your own Gmail address. Your responses and sent emails stay on your computer.

Phase 1 covers: Google sign-in, adding a form, reading new responses, sending through Gmail, and an activity log with resend.

**Nothing in this folder has been compiled or run yet.** Follow "Build and test" first and fix anything it reports.

## What you need

- Go 1.22 or newer (https://go.dev/dl/)
- A Google account
- Windows, macOS or Linux with a desktop (the sign-in is stored in the system keychain)

## 1. Build and test

```
go mod tidy          # downloads dependencies and writes go.sum
go vet ./...
go test ./...
go build -o autoemailer ./cmd/autoemailer      # on Windows: -o autoemailer.exe
```

`go test` needs no internet and no Google account. It checks the template escaping, email header safety, recipient checks, the send queue, retries, the Google reply parsing (against fake servers) and the local-server security guard.

## 2. Get Google credentials (one time, about 10 minutes)

1. Go to https://console.cloud.google.com and create a project.
2. APIs & Services → Library: enable **Gmail API** and **Google Forms API**.
3. APIs & Services → OAuth consent screen: choose **External**, fill in the app name and your email, then add these scopes:
   - `.../auth/gmail.send`
   - `.../auth/forms.body.readonly`
   - `.../auth/forms.responses.readonly`

   Leave the app in **Testing** and add your own Google address under **Test users**.
4. APIs & Services → Credentials → Create credentials → OAuth client ID → Application type **Desktop app**. Copy the client ID and client secret.

While the app is in Testing mode, Google makes sign-ins expire after 7 days and allows 100 test users. Publishing and verifying the app removes both limits (a later phase).

## 3. Run it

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

Your browser opens on a local page. Keep the terminal window open: closing it stops the app. If the browser does not open, copy the `Open:` address printed in the terminal.

To bake the credentials into the build instead of using environment variables:
```
go build -ldflags "-X autoemailer/internal/config.DefaultClientID=YOUR_ID -X autoemailer/internal/config.DefaultClientSecret=YOUR_SECRET" -o autoemailer ./cmd/autoemailer
```

## 4. First use

1. Click **Sign in with Google**. A new tab opens. Tick **every** permission box, approve, and close the tab.
2. Open your form in Google Forms for editing and copy the address from the browser (it contains `/edit`). Paste it under **Add your first form**. Public "fill in" links do not work: Google gives them a different id.
3. Choose the question that holds the email address, write the subject and message, and use the buttons to drop in answers.
4. Press **Save**, then **Send test to me**. The test goes only to your own address.
5. Fill in your own form. Within about 2 minutes (or press **Check for new responses now**) the reply is sent and appears under Activity.

Only responses submitted after you add the form are emailed. Older ones are never touched.

## Files and folders

- Data: `%AppData%\AutoEmailer` (Windows), `~/Library/Application Support/AutoEmailer` (macOS), `~/.config/AutoEmailer` (Linux), or the folder given with `--data-dir`.
  - `data.db`: forms, responses, the send log
  - `sent/YYYY-MM/<id>.eml`: a copy of each email that was sent
- The Google sign-in is kept in your operating system's keychain, not in these files.

## Options

```
autoemailer --data-dir D:\mail-data     # keep data somewhere else
autoemailer --no-browser                # print the address, do not open the browser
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
