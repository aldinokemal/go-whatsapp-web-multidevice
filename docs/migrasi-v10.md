# Migrasi ke GOWA v10 — paginasi daftar

Branch `v10` mencakup 17 operasi daftar pada server. Versi klien dan SDK perlu dicocokkan sebelum rilis.

## Perubahan bagi pengguna v9

**Urutan rilis.** Server mengunduh rilis [gowa-ui](https://github.com/aldinokemal/gowa-ui) terbaru saat berjalan. Rilis gowa-ui sebelum v10 membaca `/devices` sebagai array dan grup dengan `Name` serta `Participants`, sehingga dashboard lama menampilkan daftar perangkat kosong dan grup tanpa nama pada server v10. Rilis gowa-ui v10 (yang menerima kedua format) lebih dulu, baru rilis server v10.

Di v10, semua daftar memakai objek `{data, pagination}`. Ada dua jenis bawaan:

- **Daftar dari database GOWA** (chat, riwayat pesan, jadwal, log panggilan) dan daftar kanal berkursor mengembalikan **25 item** saat ukuran halaman dihilangkan.
- **Sepuluh daftar yang di v9 mengembalikan seluruh koleksi** (grup, anggota grup, permintaan bergabung, kontak, kontak terperinci, daftar blokir, kanal yang diikuti, langganan pembaruan kanal, daftar perangkat, konfigurasi Chatwoot) tetap mengembalikan **seluruh item** saat `limit` dihilangkan atau bernilai `0`. Kirim `limit` 1–100 untuk membaca per halaman. WhatsApp mengirim data ini sekaligus, sehingga paginasi hanya membatasi ukuran respons.

Klien v9 yang membaca daftar lengkap cukup berpindah dari `results` ke `results.data`; isi baris berubah hanya pada ringkasan grup dan anggota grup.

Rute dan tindakan utama langsung memakai kontrak v10. Versi server menjadi batas kompatibilitas; alias sementara seperti `/page` dan `_page` tidak diperlukan. Pertahankan instalasi pada v9 sampai klien siap atau uji kandidat v10 pada lingkungan terpisah. Perilaku ekspor eksplisit seperti CSV anggota grup tetap mencakup seluruh hasil.

| Operasi | Perilaku v9 | Target v10 |
|---|---|---|
| Daftar chat, jadwal pengiriman, log panggilan | 25 per halaman | Tetap 25. Selaraskan filter daftar chat, termasuk tiga keadaan `archived` (dihilangkan, benar, salah). |
| Riwayat pesan chat | 50 per halaman | 25. Kirim `limit=50` bila klien memerlukan ukuran lama. |
| Direktori kanal | 20 per halaman, kursor | 25, tetap gunakan `cursor` dan `next_cursor`. Ukuran eksplisit maksimum 50. |
| Pesan kanal, pembaruan pesan kanal | 50 per halaman, penanda ID | 25. Kirim `count=50` untuk ukuran lama. Pertahankan arah `before` atau `after` dan filter `since`. |
| Grup yang diikuti, anggota grup, permintaan bergabung | Daftar lengkap; daftar grup menyertakan roster | Tetap lengkap secara bawaan, dalam daftar terpisah. Ringkasan grup berisi `jid`, `name`, `participant_count`, dan `created_at`. |
| Kontak, kontak terperinci, daftar blokir | Daftar lengkap | Tetap lengkap secara bawaan. Identitas PN/LID yang terbukti berpasangan digabung sebelum menghitung total dan mengambil halaman. |
| Kanal yang diikuti, langganan pembaruan kanal aktif | Daftar lengkap | Tetap lengkap secara bawaan dalam perangkat yang dipilih. |
| Registrasi perangkat dan konfigurasi Chatwoot | Daftar lengkap | Tetap lengkap secara bawaan dalam kewenangan operasi masing-masing. |

## Migrasi tahap pertama

| REST (GET) | MCP | Perubahan untuk klien |
|---|---|---|
| `/chats` | `whatsapp_chat`, tindakan `list_chats` | Bawaan tetap 25. Pada kedua transport, hilangkan `archived` untuk semua chat, gunakan `true` hanya untuk arsip dan `false` hanya untuk chat aktif. |
| `/chat/{chat_jid}/messages` | `whatsapp_chat`, tindakan `get_messages` | Bawaan turun dari 50 ke 25. Klien yang memerlukan 50 pesan cukup mengirim `limit=50` di REST atau `"limit": 50` di MCP. |
| `/send/schedules` | `whatsapp_schedule`, tindakan `list` | Bawaan tetap 25. Pertahankan filter status, jenis pesan, dan pencarian saat mengambil halaman berikutnya. |
| `/call/logs` | Hanya REST | Bawaan tetap 25. Pertahankan perangkat dan filter `chat_jid` saat berpindah halaman. |

Keempat operasi memakai `limit` 1–100 dan `offset` mulai dari 0. Hilangkan kedua parameter untuk halaman awal. Klien v9 yang mengirim `limit=0` untuk memperoleh nilai bawaan harus menghilangkan parameter itu di v10. Parameter kosong atau salah tipe kini ditolak dengan HTTP 400: `limit=` dan `offset=` di semua daftar, serta filter boolean chat `archived=`, `has_media=`, `media_only=`, dan `is_from_me=`. Di v9 nilai kosong itu diabaikan; di v10 hilangkan parameternya, jangan kirim kosong. Perangkat dan filter menentukan jumlah kecocokan di `pagination.total`.

Contoh berikut memakai perangkat yang sama dengan 26 chat dalam arsip. Ambil halaman pertama dengan `GET /chats?archived=true` atau panggil alat MCP melalui `tools/call` dengan parameter berikut.

```json
{"name":"whatsapp_chat","arguments":{"action":"list_chats","archived":true}}
```

Kedua hasil berisi 25 chat dengan `pagination` bernilai `{"limit":25,"offset":0,"total":26}`. Untuk satu chat terakhir, panggil `GET /chats?archived=true&offset=25`, atau tambahkan `"offset": 25` ke `arguments` MCP. Pertahankan nilai `X-Device-Id` pada kedua permintaan. Baca halaman dari `results` di REST dan `structuredContent` di MCP. Untuk riwayat pesan, gunakan JID chat lengkap yang sama di REST dan MCP (misalnya `628123456789@s.whatsapp.net`). Objek halaman juga memuat `chat_info`. Di v10, `search` dapat digabung dengan filter waktu, media, dan pengirim. Nilai `pagination.total` menghitung seluruh pesan yang cocok dengan gabungan filter itu dan `offset` diterapkan sesudah penyaringan.

## Migrasi tahap kedua

| REST (GET) | MCP | Perubahan dari v9 |
|---|---|---|
| `/user/my/groups` | `whatsapp_user`, tindakan `my_groups` | Setiap entri `data` kini hanya memuat `jid`, `name`, `participant_count`, dan `created_at`. Ganti akses ke `JID`, `Name`, `ParticipantCount`, dan `GroupCreated` dengan nama baru tersebut. |
| `/group/participants` | `whatsapp_group`, tindakan `participants` | Baca anggota dari `data` (sebelumnya `participants`). Objek halaman masih menyertakan `group_id` dan `name`. |
| `/group/participant-requests` | `whatsapp_group`, tindakan `join_requests` | Hasil yang sebelumnya berbentuk larik langsung kini berbentuk objek dengan `data` dan `pagination`. |

Ketiganya mengembalikan seluruh item saat `limit` dihilangkan atau `0`; kirim `limit` 1–100 untuk membaca per halaman. Pada daftar grup, `search` mencocokkan sebagian nama atau JID tanpa membedakan huruf besar dan kecil. Untuk melanjutkan pencarian, pertahankan perangkat serta nilai `search` pada setiap halaman. Untuk daftar anggota atau permintaan bergabung, pertahankan `group_id` dan perangkat.

Jika workflow lama membaca `Participants` di setiap grup, pilih `jid` grup lalu panggil daftar anggota. Pada grup dengan 26 anggota, `GET /group/participants?group_id=120363000000000000@g.us` memuat ke-26 anggota. Dengan `limit=25`, halaman pertama memuat 25 anggota, lalu `limit=25&offset=25` mengembalikan anggota terakhir. Permintaan MCP yang setara untuk halaman kedua memakai argumen berikut.

```json
{"name":"whatsapp_group","arguments":{"action":"participants","group_id":"120363000000000000@g.us","limit":25,"offset":25}}
```

Untuk mengunduh seluruh daftar anggota dalam satu berkas, gunakan `GET /group/participants/export?group_id=120363000000000000@g.us`. Endpoint ini menghasilkan CSV lengkap, termasuk ketika jumlah anggota melebihi batas halaman JSON sebesar 100.

## Migrasi tahap ketiga

| REST (GET) | MCP | Isi setiap baris |
|---|---|---|
| `/user/my/contacts` | `whatsapp_chat`, tindakan `list_contacts` | `jid` dan satu `name` untuk ditampilkan. |
| `/user/my/contacts/detailed` | `whatsapp_user`, tindakan `my_contacts_detailed` | Kontak perorangan dengan `jid`, serta `lid`, `full_name`, `first_name`, `push_name`, dan `business_name` bila tersedia. |
| `/user/my/blocklist` | Hanya REST | `lid`, `pn` bila tersedia, dan `active` yang bernilai `true` atau `null` (status tidak diketahui). |

Ketiga operasi tetap menyediakan baris dalam `data` dan menambahkan `pagination`. Tanpa `limit` (atau `limit=0`) seluruh baris dikembalikan; gunakan `limit` 1–100 dan `offset` mulai dari 0 untuk membaca per halaman. Daftar diurutkan menurut JID. Untuk kontak, PN adalah JID nomor telepon dan LID adalah identitas lokal WhatsApp. Jika penyimpanan identitas perangkat mengaitkan dua entri tersebut, GOWA menampilkan satu kontak dengan JID nomor telepon. Kontak yang hanya mempunyai LID tetap menggunakan LID. Nama atau deretan angka yang sama tidak cukup untuk menyatukan kontak. Pada daftar terperinci, nilai dari entri PN diprioritaskan untuk setiap jenis nama. Jika bidang itu kosong, GOWA mengisinya dari bidang yang sama pada entri LID yang terhubung. Jika pembacaan pemetaan yang diperlukan gagal, permintaan mengembalikan galat agar klien dapat mencoba kembali. Pemetaan yang belum tersedia membiarkan kedua identitas terpisah.

Contohnya, 27 entri kontak perorangan dengan tepat satu pasangan PN/LID menghasilkan 26 kontak, dan `pagination.total` bernilai 26. Tanpa `limit`, ke-26 kontak dikembalikan. Dengan `limit=25`, ambil kontak terakhir melalui `GET /user/my/contacts/detailed?limit=25&offset=25` atau kirim parameter berikut ke MCP pada perangkat yang sama.

```json
{"name":"whatsapp_user","arguments":{"action":"my_contacts_detailed","limit":25,"offset":25}}
```

Pada daftar blokir, GOWA menyatukan entri PN dengan entri LID jika WhatsApp memberikan hubungan aktif yang tidak ambigu. Bidang `lid` dapat berisi JID nomor telepon jika itu identitas entri dari WhatsApp. Untuk mengecek keberadaan seseorang setelah operasi blokir, baca halaman berikutnya bila diperlukan. Perubahan paginasi hanya berlaku untuk pembacaan daftar; `POST /user/block` dan `POST /user/unblock` tetap mengembalikan entri yang dikirim WhatsApp untuk perintah tersebut.

## Migrasi tahap keempat

| REST (GET) | MCP | Isi `data` |
|---|---|---|
| `/user/my/newsletters` | `whatsapp_user`, tindakan `my_newsletters` | Kanal yang diikuti perangkat, dengan metadata seperti `id` dan `thread_metadata.subscribers_count`. |
| `/newsletter/live-updates` | `whatsapp_newsletter`, tindakan `live_updates_list` | Langganan yang didaftarkan perangkat agar GOWA memperbarui izin penerimaan pembaruan kanal. |

Kedua daftar diurutkan menurut JID kanal. Tanpa `limit` (atau `limit=0`) seluruh entri dikembalikan seperti di v9; gunakan `limit` 1–100 dan `offset` mulai dari 0 untuk membaca per halaman pada perangkat yang sama. Dengan 26 kanal yang diikuti dan `limit=25`, kanal terakhir tersedia melalui `GET /user/my/newsletters?limit=25&offset=25` atau permintaan MCP berikut.

```json
{"name":"whatsapp_user","arguments":{"action":"my_newsletters","limit":25,"offset":25}}
```

GOWA mengambil daftar kanal dari WhatsApp, memilih baris yang diminta, lalu meminta detail hanya untuk kanal di baris tersebut yang jumlah pelanggannya belum tersedia atau bernilai nol. Jika permintaan detail gagal, klien tetap menerima metadata kanal dari daftar awal.

Untuk langganan pembaruan, `pagination.total` menghitung semua langganan yang masih terdaftar untuk perpanjangan pada perangkat yang dipilih. Langganan tetap terhitung saat GOWA mencoba kembali perpanjangan, termasuk setelah izin sebelumnya kedaluwarsa. Periksa `expires_at` dan `last_error` untuk melihat keadaan izin tersebut.

## Migrasi tahap kelima

Ketiga operasi tersedia di REST dan alat MCP `whatsapp_newsletter`. Ambil penanda dari `results` di REST atau `structuredContent` di MCP. Perangkat, kanal, dan filter harus sama sepanjang pembacaan.

| REST (GET) | Tindakan MCP | Ukuran bawaan v9 → v10 | Cara melanjutkan |
|---|---|---|---|
| `/newsletter/directory` | `directory` | `limit` 20 → 25 (maksimum 50) | Selama `has_more=true`, teruskan `next_cursor` sebagai `cursor` dengan pencarian atau filter penjelajahan yang sama. Berhenti ketika `has_more=false`. |
| `/newsletter/messages` | `messages` | `count` 50 → 25 (maksimum 100) | Hilangkan `before` untuk pesan terbaru. Gunakan `next_before` dari setiap halaman berisi data untuk mengambil pesan yang lebih lama. |
| `/newsletter/message-updates` | `message_updates` | `count` 50 → 25 (maksimum 100) | Mulai dengan `after` berupa ID server positif yang sudah diketahui. Ganti `after` dengan `next_after` pada setiap halaman berikutnya. Jika memakai `since`, pertahankan waktu Unix awal dalam detik. |

Misalnya, pencarian direktori `search_text=news` mengembalikan `next_cursor` bernilai `abc+/=`. Untuk REST, kirim `GET /newsletter/directory?search_text=news&cursor=abc%2B%2F%3D`. Untuk MCP, kirim nilai asli `"cursor":"abc+/="` bersama `"search_text":"news"`. Kursor hanya berlaku untuk hasil kueri yang menghasilkannya.

Untuk pesan dengan ID server 138, 145, dan 141, respons membawa `next_before=138`, yaitu ID terkecil pada halaman. Untuk pembaruan dengan ID yang sama, respons membawa `next_after=145`, yaitu ID terbesar. Gunakan nilai tersebut langsung sebagai batas eksklusif, termasuk ketika ID tidak berurutan atau beberapa pembaruan memiliki waktu yang sama. Contoh berikut melanjutkan pembaruan melalui MCP dengan filter waktu yang sama.

```json
{"name":"whatsapp_newsletter","arguments":{"action":"message_updates","newsletter_id":"120363024512399999@newsletter","after":145,"since":1782777600}}
```

Pada daftar pesan dan pembaruan, penanda menunjukkan posisi untuk permintaan berikutnya. Halaman pendek tetap dapat dilanjutkan; pemeriksaan terakhir dapat menghasilkan `data: []` tanpa penanda. Jika WhatsApp memberi kursor yang tidak maju atau halaman pesan dengan ID ganda, ID tidak valid, atau ID di luar batas yang diminta, GOWA mengembalikan galat. Simpan penanda setelah seluruh halaman berhasil diproses. Klien yang membaca seluruh direktori sebaiknya mencatat kursor yang sudah dipakai dan melaporkan galat jika kursor lama muncul kembali dalam rangkaian permintaan. Ketiga operasi membaca keadaan WhatsApp saat tiap permintaan berlangsung, sehingga perubahan data upstream di tengah pembacaan dapat memengaruhi hasil.

## Migrasi tahap keenam

Kedua operasi berikut tersedia melalui REST dan mengikuti autentikasi API yang dikonfigurasi di server. Pada v9, seluruh baris berada langsung di `results`. Di v10, baca `results.data` dan `results.pagination`. Tanpa `limit` (atau `limit=0`) seluruh baris dikembalikan; `limit` eksplisit maksimum 100, dengan offset awal 0.

| Rute GET | Cakupan dan isi baris |
|---|---|
| `/devices` | Rute administrasi ini dapat dipanggil tanpa memilih perangkat. Hasil memuat inventaris slot dari pengelola perangkat yang sama dengan `id`, `state`, dan `created_at`; `jid`, `phone_number`, dan `display_name` muncul bila tersedia. |
| `/chatwoot/configs` | Saat `CHATWOOT_ENABLED=true`, rute administrasi ini mengembalikan konfigurasi per perangkat yang tersimpan tanpa perlu memilih perangkat. Token API tetap tersamarkan pada setiap halaman. Bidang `webhook_secret_set` menunjukkan apakah rahasia webhook telah diisi. |

Daftar perangkat memakai urutan waktu pembuatan terlama lalu ID perangkat. Konfigurasi Chatwoot diurutkan berdasarkan `device_id`. Untuk 26 slot, `GET /devices` mengembalikan ke-26 baris dengan `total=26`. Dengan `limit=25`, halaman pertama berisi 25 baris, lalu `GET /devices?limit=25&offset=25` mengembalikan satu baris.

## Rute perangkat dan bentuk respons

v10 memakai satu API siklus perangkat, yaitu `/devices/{device_id}/...`, dengan perangkat dipilih dari path. Rute `/app` yang memilih perangkat lewat header dihapus tanpa alias:

| Rute v9 (dihapus) | Pengganti di v10 |
|---|---|
| `GET /app/login` | `GET /devices/{device_id}/login` |
| `GET /app/login-with-code?phone=` | `POST /devices/{device_id}/login/code` dengan JSON `{"phone":"628912344551"}` |
| `GET /app/logout` | `POST /devices/{device_id}/logout` |
| `GET /app/reconnect` | `POST /devices/{device_id}/reconnect` |
| `GET /app/status` | `GET /devices/{device_id}/status` (kini juga memuat `jid`) |
| `GET /app/devices` | `GET /devices` |
| `GET /app/passkey` | `GET /devices/{device_id}/passkey` |
| `POST /app/passkey/response` | `POST /devices/{device_id}/passkey/response` |
| `POST /app/passkey/confirm` | `POST /devices/{device_id}/passkey/confirm` |

`/app` kini hanya berisi rute server: `/app/info` dan `/app/metrics`. Logout dan reconnect memakai POST, dan hasilnya memuat `device_id` seperti rute perangkat lain.

`GET /group/info` (dan tindakan MCP `whatsapp_group` `info`) kini mengembalikan bidang snake_case yang sama dengan daftar grup dan pratinjau tautan undangan: `jid`, `name`, `topic`, `owner_jid`, `owner_pn`, `created_at`, `participant_count`, `admin_count`, `is_locked`, `is_announce`, `is_ephemeral`, `disappearing_timer`, `is_join_approval_required`, `member_add_mode`, `addressing_mode`, `is_parent`, `linked_parent_jid`, `is_default_sub_group`, dan `is_suspended`. REST dan MCP kini memakai bentuk yang sama; sebelumnya MCP membungkusnya dalam `data`. Daftar anggota tidak lagi disertakan; baca dari `GET /group/participants`.

Setiap entri `devices` pada `GET /user/info` kini memakai `user`, `agent`, `device`, `server`, dan `ad` (huruf kecil), bukan `User`, `Agent`, `Device`, `Server`, dan `AD`.

**Identitas webhook berubah.** `device_id` pada webhook kini berisi ID perangkat yang sama dengan REST (`X-Device-Id` dan `/devices/{device_id}`), sedangkan JID akun pindah ke `device_jid`. `session_id` dihapus. Nama `device_id` tetap ada tetapi nilainya berubah, jadi konsumen yang membaca `device_id` sebagai JID tidak akan mendapat error; ganti pembacaannya ke `device_jid` sebelum memakai server v10. Event yang JID-nya belum terpetakan ke perangkat tidak memuat `device_id`, sedangkan event perangkat selalu memuatnya.

Pesan kontak memakai `display_name` dan lokasi memakai `latitude` serta `longitude`. Untuk pesan daftar, baca `button_text`, `footer_text`, `list_type` dan `sections[].rows[].id`. Pesanan hanya mengirim bidang snake_case, termasuk `order_id`, `item_count` dan `currency`. Lihat [contoh payload](webhook-payload.md) untuk bentuk lengkap. Konteks protokol dan kunci media kutipan tidak disertakan.

Saat sesi WhatsApp belum siap atau koneksi terputus, tangani HTTP 409 `DEVICE_NOT_READY` dengan memeriksa status perangkat. HTTP 401 tetap menandakan masalah autentikasi API.

Setiap webhook kini memuat `timestamp` di tingkat atas, termasuk event `message`, `message.reaction`, `message.revoked`, `message.edited`, dan `message.deleted`. Event pesan tetap menyimpan salinannya di `payload.timestamp`.

## Scope MCP OAuth

Token OAuth untuk `/mcp` kini membawa izin eksplisit: `whatsapp:read`, `whatsapp:send`, `whatsapp:manage`, `whatsapp:delete`, dan `whatsapp:session`. Otorisasi kini dua langkah. Langkah pertama hanya meminta username dan password `APP_BASIC_AUTH`. Setelah login berhasil, halaman persetujuan menampilkan izin yang dapat dicabut satu per satu dan daftar perangkat terdaftar. Izin `whatsapp:delete` dan `whatsapp:session` tidak pernah dicentang otomatis, meskipun diminta klien. Pengguna wajib mencentang perangkat yang boleh dipakai klien atau sengaja mencentang **All devices**, karena opsi itu tidak dicentang secara bawaan. Daftar perangkat tidak pernah tampil sebelum login. Tool tanpa aksi yang diizinkan tidak muncul di `tools/list`, dan aksi di luar izin atau perangkat di luar grant menghasilkan galat tool. Basic Auth tetap memiliki akses penuh.

Grant lama dengan scope `mcp` dicabut saat penyimpanan OAuth dibuka, sehingga klien seperti connector Claude perlu mengotorisasi ulang setelah upgrade. Rincian ada di [MCP OAuth](mcp-oauth.md#permissions-and-devices).

GOWA v9 mengabaikan scope tersebut sehingga token v10 yang terbatas mendapat akses penuh di v9. Sebelum downgrade ke v9, cabut seluruh grant OAuth: hentikan GOWA lalu hapus database OAuth (bawaan `storages/oauth.db`).

## Webhook dan perangkat

- `webhook_url` perangkat (`POST /devices`, `PATCH /devices/{device_id}/webhook`) kini harus berupa URL `http` atau `https` dan boleh berisi beberapa URL yang dipisah koma. Nilai lain ditolak dengan `VALIDATION_ERROR`. `webhook_headers` baru dikirim hanya ke URL perangkat; header global `WHATSAPP_WEBHOOK_HEADERS` hanya ke URL global. Respons hanya mengembalikan penanda `webhook_secret_set` dan `webhook_headers_set`. `PATCH` mempertahankan kolom yang tidak dikirim. Saat daftar URL berubah, kirim ulang kredensial yang diperlukan karena server menghapus kredensial lama. Untuk menghapus salah satunya, kirim `"webhook_secret":""` atau `"webhook_headers":{}`.
- Setiap URL webhook dikirim paralel. Retry mengikuti `WHATSAPP_WEBHOOK_MAX_ATTEMPTS`, `WHATSAPP_WEBHOOK_RETRY_DELAY`, dan `WHATSAPP_WEBHOOK_TIMEOUT` (bawaan 5 kali, 1s berlipat, 10s), tidak lagi berhenti setelah 30 detik. Penerima kini melihat `X-Webhook-Request-Id`, `X-Webhook-Attempt`, `X-Webhook-Timestamp`, dan `X-Webhook-Signature-256` di samping `X-Hub-Signature-256` yang tidak berubah.
- Proxy per perangkat (`PUT /devices/{device_id}/proxy`) mengalahkan `WHATSAPP_PROXY`. Kolom ini baru di v10; setelah downgrade ke v9 perangkat kembali memakai `WHATSAPP_PROXY`.
- Header `Idempotency-Key` pada endpoint kirim REST mencegah pesan ganda saat permintaan diulang. Untuk jadwal, kunci yang sama pada slot yang sama mengembalikan jadwal semula. Server v9 mengabaikan header itu, jadi klien jangan mengandalkannya sebelum server v10 terpasang.

## Cara membaca hasil

REST dan MCP memakai satu DTO dan use case untuk operasi yang sama. Pada perangkat, hak akses, filter, serta keadaan data yang sama, daftar item, bidang, urutan, dan metadata halaman harus sama. Untuk daftar offset, REST meletakkan objek halaman di `results` dan MCP di `structuredContent`. Berikut contoh isi objek untuk satu grup.

```json
{
  "data": [
    {
      "jid": "120363000000000000@g.us",
      "name": "Operasional",
      "participant_count": 42,
      "created_at": "2026-01-15T08:00:00Z"
    }
  ],
  "pagination": { "limit": 0, "offset": 0, "total": 1 }
}
```

- **Offset.** Terapkan scope dan filter sebelum menghitung total. Mulai dari 0. Tambahkan jumlah item yang diterima untuk offset berikutnya; berhenti pada halaman kosong atau ketika offset berikutnya mencapai total. Gunakan pengurutan deterministik dengan ID unik sebagai pembeda. Data yang berubah di tengah pembacaan dapat memengaruhi halaman berikutnya.
- **Kursor dan ID.** Teruskan kursor asli atau penanda ID yang sah sambil mempertahankan filter dan perangkat. Pembaruan kanal tetap membutuhkan `after`. Gunakan aturan akhir per operasi pada bagian migrasi tahap kelima. Total hanya tersedia jika disediakan oleh sumber.
- **Ukuran.** Daftar dari database dan kanal berkursor: default 25, rentang 1–100, maksimum direktori 50; nol eksplisit ditolak. Sepuluh daftar yang dahulu lengkap: tanpa `limit` atau `limit=0` berarti seluruh item, rentang eksplisit 1–100, dan `pagination.limit` bernilai 0 saat tidak dibatasi. Tolak ukuran salah tipe, negatif, atau melebihi batas. Hasil kosong memakai `data: []`.
- **Biaya upstream.** Pada revisi whatsmeow `f9f3b1a41006`, `Client.GetJoinedGroups` meminta peserta dalam satu kueri grup. GOWA mengambil halaman dari hasil kueri itu dan hanya mengirim ringkasan grup ke klien.

## Pembagian pekerjaan

Perubahan server ditujukan ke branch `v10`. Repositori UI, n8n, dokumentasi publik, dan SDK memiliki siklus versi masing-masing. Gunakan kandidat server dari branch ini untuk pengujian integrasi sebelum rilis.

| PR yang direncanakan | Lingkup | Kriteria penerimaan |
|---|---|---|
| 1 · Server | Daftar chat, riwayat chat, jadwal, log panggilan (4 operasi) | Tes dasar melalui Fiber dan MCP, default 25, filter archived utuh, halaman SQL stabil pada waktu yang sama termasuk jalur pencarian. |
| 2 · Server | Grup, anggota, permintaan bergabung (3) | Ringkasan tanpa data anggota/pemilik, hitungan anggota benar ketika ukuran upstream kosong namun roster tersedia, ekspor CSV lengkap. |
| 3 · Server | Kontak, kontak terperinci, blokir (3) | Pertahankan semantik PN/LID dan hak akses; buktikan deduplikasi lintas batas halaman. |
| 4 · Server | Kanal yang diikuti dan langganan aktif (2) | Scope perangkat, urutan stabil, pengayaan mahal hanya pada halaman terpilih jika tidak memengaruhi seleksi. |
| 5 · Server | Direktori, pesan kanal, pembaruan pesan kanal (3) | Verifikasi arah kelanjutan, halaman akhir, batas direktori dan field yang tersedia dari versi whatsmeow terpasang. |
| 6 · Server | Registrasi perangkat dan konfigurasi Chatwoot (2) | Pertahankan perbedaan inventaris dan akses, uji konfigurasi dengan token tersamarkan. |
| 7 · UI | Tampilan dan pemilih yang membaca daftar | Perangkat dan grup ke-26 dapat ditemukan; mengganti filter atau perangkat kembali ke halaman awal. Uji UI yang dapat diperbarui otomatis terhadap versi server yang didukung. |
| 8 · n8n | Versi node dan migrasi workflow | Daftar lengkap membaca seluruh item secara bawaan (Page Size 0), daftar lain satu halaman 25; pilihan ambil semua meneruskan halaman sampai tuntas. Kesalahan halaman kedua tidak menghasilkan sukses parsial. Workflow yang butuh roster memakai operasi anggota atau ekspor. |
| 9 · Dokumentasi dan SDK | OpenAPI, dokumentasi REST/MCP, SDK Go, Node, PHP | Setiap operasi berubah memiliki contoh v9/v10, bidang yang pindah/hilang, ukuran lama/baru dan contoh halaman berikutnya. SDK kandidat dapat mendeserialisasi dan melanjutkan halaman. |
| 10 · Verifikasi rilis | Uji lintas klien dan catatan perubahan | Matriks seluruh 17 operasi lulus pada nama utama. Panduan migrasi menyebut versi klien dan paket SDK yang benar-benar tersedia serta risiko upgrade sebelum alur lama dimigrasikan. |

Pada tiap PR server, ubah DTO, use case, adapter yang tersedia, OpenAPI dan skema MCP bersama-sama. Rangkaian PR 1–6 langsung menerapkan perilaku akhir di branch v10. PR 10 memverifikasi dan mendokumentasikan hasilnya.

## Urutan migrasi klien

1. Siapkan kandidat server v10 dan spesifikasi yang terkait dengan revisinya. Pin deployment v9 yang masih dipakai workflow lama.
2. Bangun SDK kandidat dari spesifikasi tersebut. Uji UI dan n8n terhadap v9 dan kandidat v10 sesuai versi yang diklaim didukung. Pastikan pembaruan otomatis UI tidak menyebabkan UI baru memanggil kontrak v10 pada server v9.
3. Migrasikan konsumen. Pada n8n bedakan pekerjaan satu halaman, pekerjaan yang membaca seluruh halaman, dan pekerjaan yang membutuhkan data detail. Bandingkan jumlah serta isi hasil untuk dataset tetap, termasuk kegagalan di tengah iterasi. Catat dukungan server minimum secara eksplisit untuk klien khusus v10.
4. Publikasikan panduan upgrade dan matriks versi sebelum pengguna diarahkan beralih. Koordinasikan tag server, publikasi SDK sesuai `info.version`, dan rilis klien. Selama paket kompatibel belum tersedia bagi konsumen terkait, pertahankan deployment tersebut pada v9.

## Verifikasi sebelum rilis

- Untuk 13 operasi REST dan MCP, gunakan database sementara atau fixture WhatsApp deterministik dengan use case produksi. Kirim permintaan melalui Fiber dan MCP `tools/call` dengan skema aktif. Isi parameter bisnis wajib dan hilangkan ukuran halaman. Bandingkan dengan urutan ID dan isi yang sudah ditentukan dari fixture.
- Dengan 26 entri pada perangkat A serta entri pengecoh di B, uji ukuran eksplisit 25 pada kedua transport. Keduanya harus mengembalikan 25 entri identik lalu satu entri. Uji nilai waktu/nama yang sama di batas halaman. Bandingkan tipe, nilai, nama bidang, urutan dan metadata, termasuk JSON dalam teks fallback MCP bila tersedia. Saat ukuran dihilangkan, verifikasi hasil sesuai jenis daftar. Daftar lengkap harus mengembalikan 26 entri dan daftar berhalaman harus mengembalikan 25.
- Untuk empat operasi yang hanya tersedia di REST (log panggilan, daftar blokir, registrasi perangkat, konfigurasi Chatwoot), gunakan acuan dan asersi setara sesuai scope. Periksa token tersamarkan serta hak akses administratif.
- Uji kolom, pencarian, hasil kosong dan offset lewat akhir. Uji ukuran 1, 25, 100, 101 dan batas direktori 50/51, selain input salah tipe atau negatif. Untuk sumber berkursor, uji kelanjutan dan terminasi sesuai kontrak asli pada sumber tetap.
- Uji 450 grup dan anggota dengan nomor penanda. Ukur hasil REST serta kedua representasi MCP, pastikan nomor penanda tidak terserialisasi dalam ringkasan, dan verifikasi ekspor serta pembacaan semua halaman klien lengkap.
- Jalankan tes, vet, dan build dari `src/`, validasi OpenAPI dan skema MCP, serta jalankan pengujian UI, n8n, dan SDK yang terdampak. Dokumentasikan apa yang diverifikasi dengan fixture dan apa yang diverifikasi terhadap WhatsApp.

## Pemeriksaan sebelum memperbarui server

- Pastikan flag yang diatur eksplisit memang diinginkan. Flag kini mengalahkan variabel lingkungan. Gunakan satuan waktu, misalnya `1h` atau `300s`. Nilai interval tanpa satuan menghentikan startup.
- Rotasi kredensial yang pernah masuk ke log melalui `WHATSAPP_WEBHOOK_HEADERS`. Periksa juga arsip log dan berkas lama `storages/history-*.json`. Server tidak lagi membuat dump tersebut dan tidak menghapus berkas lama.
- Untuk instalasi yang pernah mengimpor riwayat langsung ke PostgreSQL Chatwoot, jalankan ulang impor untuk rentang terdampak agar tautan percakapan lama memakai `display_id`. Lakukan pencadangan dan verifikasi pemetaan akun, inbox, serta kontak terlebih dahulu. Impor membaca maksimal 500 pesan per chat. Periksa tautan lama di luar batas tersebut secara terpisah.
- Jika memakai `DB_KEYS_URI`, uji sesi yang dulu dipasangkan saat server sudah berjalan. Perbaikan pemasangan baru tidak memindahkan kunci lama secara otomatis.
- Pilih slot yang akan dipasangkan di `/ws?device_id=...` sebelum meminta kode. `/app/info` menandai dukungan nomor telepon dalam badan permintaan melalui `login_code_body`.
- Untuk meneruskan media dengan referensi kedaluwarsa, aktifkan `force_reupload` sebelum pengiriman. Handler forward tidak mengirim ulang dengan ID baru bila konfirmasi WhatsApp belum diterima. Aksi bintang dan hapus untuk diri sendiri memerlukan salinan pesan pada chat serta akun yang dipilih.
