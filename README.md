# GemFactory
Telegram bot for tracking music releases and downloading media clips.

## Features
- **Release Schedule**: Fetches release dates, filtered against the active artist list stored in DB.
- **Filters**: View releases by month, filtered by gender (`-f` / `-m`) or user-defined artist lists.
- **Auto-Updates**: Keeps the release calendar up to date in the background.
- **Media Downloader**: Download video clips, GIFs, MP3 audio, and translated subtitles via yt-dlp.
- **Subtitle Translation**: Subtitle translation via Gemini, with YouTube auto-translate as the fallback.
- **Web Admin Panel**: Web UI to manage artists, releases, cookies, scraper settings, and translation settings.
- **Dynamic Configuration**: Settings are stored in DB and updated in real-time.

## Commands

### User Commands
- `/start` - Start interaction
- `/help [topic]` - Show available commands
- `/month [month]` - Show releases for month (e.g., `/month april`)
- `/month [month] -f` - Female artists only
- `/month [month] -m` - Male artists only
- `/search [artist]` - Search releases by artist
- `/artists` - Show active artists lists
- `/clip [url] [start] [end] [720p] [hq]` - Download video clip
- `/subs [url] [start] [end] [lang] [720p] [hq] [nollm]` - Cut clip with burned-in subtitles; `nollm` uses YouTube auto-translate, skipping AI providers
- `/gif [url] [start] [end]` - Download clip as GIF
- `/mp3 [url] [start] [end]` - Extract audio track; without times, the full track
- `[X post url] [ru|en]` - Download an X post; with `ru` or `en` the caption is translated via Gemini

### Admin Commands
- `/add_artist [name] [-f|-m]` - Add artist to list
- `/remove_artist [name]` - Remove artist from list
- `/admin` - Admin panel entry
- `/metrics` - Bot metrics
- `/parse [month] [year]` - Parse releases for specific month/year
- `/export` - Export all artists

The bot remembers the Telegram user ID of the first `ADMIN_USERNAME` account that writes to it in private and checks that ID from then on. To move the admin role to another account with the same username, delete the `ADMIN_CHAT_OWNER` row from `gemfactory.config` and restart the bot.

## Project Structure

```
gemfactory/
├── cmd/bot/                 # Application entry point
├── internal/
│   ├── app/                # App orchestration and router
│   ├── config/             # Configuration management
│   ├── downloader/         # yt-dlp downloader, ffmpeg & translator
│   ├── handlers/           # Telegram command handlers
│   ├── keyboard/           # UI builders
│   ├── logger/             # Logging setup
│   ├── middleware/         # Rate limiting & logging
│   ├── model/              # Domain models
│   ├── notify/             # Admin Telegram notifications
│   ├── scraper/            # Data fetchers and parsers
│   ├── service/            # Business logic
│   ├── settings/           # Settings registry and defaults
│   ├── storage/            # Database repositories
│   ├── telegram/           # Bot API client
│   ├── translate/          # Subtitle translation
│   ├── web/                # Admin web panel & REST API
│   └── worker/             # Background jobs
└── migrations/             # SQL migrations
```

## Running

1. Configure `.env` (see `env.example`).
2. Run with Docker:
   ```bash
   docker compose --env-file .env -f deployments/docker-compose.yml up -d
   ```

For local development (also used by the `Dev` script in `t3.json`), create `.env.test` from `env.example` and run:
```bash
docker compose --env-file .env.test -f deployments/docker-compose.dev.yml up --build
```
The web panel listens on `http://127.0.0.1:9095`.

If YouTube, X, TikTok, or Instagram asks for login, open the **Cookies** tab in the web panel and paste a Netscape `cookies.txt` export. Domains are grouped automatically, and no restart is needed.

## License
MIT
