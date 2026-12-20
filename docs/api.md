---
title: API dan CLI — AI Memory
date: 2026-11-21
status: draft
owner: Lendra
tags: [api, cli, mcp]
---
# API dan CLI — AI Memory

Dua antarmuka: CLI untuk manusia dan agent shell, MCP stdio server untuk agent tool. Keduanya memanggil engine yang sama.

## CLI

```
aimem remember <title> [flags]     simpan satu item
aimem recall <query> [flags]       cari memory
aimem show <id> [flags]            tampilkan satu item penuh
aimem forget <id>... [flags]       hapus item
aimem mark <id>... [flags]         set atau kosongkan flag fundamental
aimem feedback <id> <outcome>      catat useful|dead_end|corrected
aimem promote [<id>] [flags]       pindahkan item terbukti ke scope global
aimem reflect [flags]              tulis LESSONS.md
aimem stats [flags]                jumlah baris dan ukuran database
aimem prune [flags]                buang item dan signal lama
aimem mcp                          jalankan MCP stdio server
aimem version
```

Flag global: `--db PATH` (override path database), `--json` (output machine readable).

`--db` menaruh kedua scope dalam satu file database. Item tetap dipisahkan lewat kolom `scope`, jadi recall tidak pernah melaporkan item yang sama dua kali dan filter `--scope` tidak bocor ke scope lain.

Nama binary bisa `aimem`, `ai-memory`, `aimemory`, `ai-memory-cli`, atau `aimem-cli`. Semua nama memakai direktori data yang sama, jadi mengganti nama tidak memecah memory.

### Perintah

| Perintah | Flag | Default | Perilaku |
|---|---|---|---|
| `remember` | `--kind` | `fact` | `fact`, `decision`, `procedure`, `preference`, `lesson`, `dead_end`, `correction`, `reference` |
| | `--body` | kosong | detail, maksimal 32768 byte |
| | `--scope` | `project` | `project` atau `global` |
| | `--tag` | kosong | repeatable, maksimal 8 tag, lowercase |
| | `--allow-duplicate` | false | simpan walau ada item yang mirip |
| | `--fundamental` | false | tandai sebagai ilmu fundamental, prune tidak pernah membuangnya |
| `recall` | `--scope` | `all` | `all`, `project`, `global` |
| | `--limit` | `5` | jumlah item maksimum |
| | `--tokens` | `600` | budget token perkiraan |
| | `--kind` | semua | repeatable, filter jenis |
| | `--include-dead-ends` | false | sertakan item dead_end dan corrected |
| | `--full` | false | body penuh, abaikan batas token |
| `feedback` | `--correction` | kosong | isi koreksi saat outcome `corrected` |
| | `--source` | `cli` | sumber sinyal, dipakai untuk korroborasi |
| `mark` | `--clear` | false | kosongkan flag fundamental, bukan mengesetnya |
| `promote` | `--list` | false | hanya tampilkan kandidat, tanpa memindahkan |
| `reflect` | `--out` | `<scope>/LESSONS.md` | path output |
| | `--scope` | `all` | scope yang direfleksi |
| `stats` | `--scope` | `all` | scope yang dihitung |
| `prune` | `--idle-days` | `180` | item tak terpakai lebih lama dari ini dibuang |
| | `--signal-days` | `365` | signal lebih lama dari ini dibuang |
| | `--stale-days` | `1825` | item non fundamental yang tidak dipanggil lagi selama ini dibuang |
| `code` | | | sub-namespace untuk index kode, lihat bagian "Index kode" |

Flag boleh muncul sebelum atau sesudah argumen posisional. `aimem remember judul --kind fact` dan `aimem remember --kind fact judul` setara.

### Index kode

Namespace `code` memetakan kode Go project jadi graph simbol: fungsi, tipe, value, dan panggilan antar simbolnya. Database-nya terpisah dari memory, di `<project-root>/.aimem/code.db`, karena index kode mati pada tiap commit sedangkan memory berumur panjang.

| Perintah | Flag | Default | Perilaku |
|---|---|---|---|
| `code index` | | | bangun ulang index project. Path opsional sebagai argumen pertama |
| | `--max-files` | `0` | batas jumlah file yang di-index, 0 berarti tanpa batas |
| | `--no-doc` | false | jangan simpan doc comment, index jadi lebih kecil untuk repo besar |
| `code status` | | | statistik index: jumlah simbol, edge, file, package, ukuran database, umur index |
| `code recall` | `--limit` | `20` | cari simbol lewat nama, signature, dan doc comment |
| `code show` | `--full` | false | source satu simbol. `--full` menampilkan seluruh file |
| `code callers` | | | daftar yang memanggil sebuah simbol |
| `code callees` | | | daftar yang dipanggil sebuah simbol |
| `code impact` | `--depth` | `2` | radius dampak, dikelompokkan per jarak |
| `code files` | | | daftar file yang ter-index |

Symbol bisa dipanggil dengan nama pendek: `Greet`, `lib.Greet`, atau `example.com/sample/lib.Greet` ketemu simbol yang sama. Kalau nama ambigu, yang exported menang.

Index dibangun ulang penuh setiap kali `code index` jalan. Sebuah panggilan bisa berasal dari file yang tak berubah tapi mengarah ke file yang berubah, jadi menyimpan baris lama akan membuat graph menggambarkan kode yang sudah tidak ada. Content hash tiap file tetap dicatat, jadi hasilnya bisa melaporkan file mana yang berubah sejak index sebelumnya.

Query retrieval berbasis token, sama seperti memory: query yang tidak berbagi token dengan isi index tidak ditemukan. Query dalam Bahasa Inggris yang memakai nama simbol selalu ketemu.

### Batas

| Batas | Nilai |
|---|---|
| Panjang judul | 120 byte |
| Panjang body | 32768 byte |
| Jumlah tag | 8 |
| Panjang ID | 8 karakter |
| Similarity duplikat | 0,75 |
| Bahasa isi item | English (title dan body), istilah teknis tetap apa adanya |

Bahasa item aimem dibatasi English supaya retrieval lintas project konsisten: dedupe dan FTS5 berbasis token, jadi satu bahasa membuat item yang sama mudah dikenali. Dokumentasi repo, README, komentar kode, dan output CLI ke user boleh English atau Bahasa Indonesia.

### Environment

| Variabel | Arti |
|---|---|
| `AI_MEMORY_HOME` | direktori untuk scope global. Default `~/.aimem` |
| `AI_MEMORY_PROJECT` | direktori untuk scope project. Default `~/.aimem/project-memory/<project-id>` |

Project root dicari dari direktori kerja ke atas, mencari `.git`, `go.mod`, `package.json`, `pyproject.toml`, `Cargo.toml`, atau direktori data `.aimem`.

Jika tidak ada marker di atas direktori kerja, **scope project tidak tersedia**. Tidak ada database yang dibuat di folder itu, dan perintah yang hanya membaca (`stats`, `recall`, `show`) berjalan dengan scope global saja. Perintah yang menulis dengan `--scope project` akan gagal dengan pesan jelas: jalankan dari dalam project, atau gunakan `--scope global`.

Direktori home pengguna (`~`) tidak pernah dianggap sebagai project root: scope global sudah berada di sana, jadi menganggapnya sebagai project akan membuat kedua scope menabrak file database yang sama (`~/.aimem/data.db`). Gunakan variabel `AI_MEMORY_PROJECT` bila ingin menetapkan lokasi project secara eksplisit.
Store project disimpan di dalam direktori global (`~/.aimem/project-memory/<project-id>/`), bukan di dalam folder project. Jadi project dihapus, dipindah, atau di-checkout ulang di mesin lain, memory-nya tetap ada.

`<project-id>` ditentukan oleh registry di `~/.aimem/project-memory/projects.json`, bukan dari hash path langsung. Registry memakai git remote sebagai kunci utama: remote menandai repository, bukan checkout, jadi project yang dipindah ke path lain atau di-clone di mesin lain tetap menunjuk ke store yang sama. Remote dinormalisasi dulu (https dan ssh untuk repo yang sama dianggap satu), lalu di-hash, jadi URL yang memuat kredensial tidak pernah tersimpan dalam bentuk terang. Project tanpa remote dicocokkan lewat path, dan kalau checkout lamanya sudah hilang, itu dibaca sebagai perpindahan. Dua project yang hidup bersamaan tidak pernah berbagi store.
Store project yang masih berada di `<project-root>/.aimem/data.db` dipindahkan ke lokasi baru pada run berikutnya. Perpindahan itu memindahkan database beserta file `-wal` dan `-shm`-nya, jadi transaksi yang belum ter-checkpoint tidak hilang. Store yang sudah ada di lokasi baru tidak pernah ditimpa.

Server MCP mencari ulang project root setiap kali scope project dibutuhkan, jadi repo yang diinisialisasi setelah server berjalan tetap terbaca tanpa restart. Perintah CLI mencari ulang sekali per pemanggilan.

### Output `stats`

Untuk manusia, ukuran database ditulis dengan satuan biner supaya angkanya tetap terbaca:

```console
$ aimem stats
project (/home/you/.aimem/project-memory/3f2a91c04b7de815/data.db)
  size: 92.0 KiB
  items: 3
  signals: 0
  relations: 0
  embeddings: 0
```

Satuan yang dipakai: `B`, `KiB`, `MiB`, `GiB`, `TiB`, `PiB`. Nilai di bawah 1 KiB tetap ditampilkan sebagai byte bulat (`512 B`), di atasnya satu angka desimal.

Untuk mesin, `--json` tetap menyimpan jumlah byte mentah di `size_bytes`. Field itu tidak berubah:

```json
{
  "scope": "project",
  "path": "/home/you/.aimem/project-memory/3f2a91c04b7de815/data.db",
  "rows": {
    "embeddings": 0,
    "items": 3,
    "relations": 0,
    "signals": 0
  },
  "size_bytes": 94208
}
```

Jadi output abbreviate hanya berlaku untuk output teks. Consumer JSON tidak terpengaruh dan tidak perlu parsing satuan.

## MCP server

JSON-RPC 2.0 over stdio, satu pesan JSON per baris.

Server ini **dual-era**: menjawab protokol modern `2026-07-28` (stateless, tanpa handshake) dan handshake legacy (`initialize` + `notifications/initialized`) untuk client yang belum mendukung era modern.

### Methods

| Method | Era | Hasil |
|---|---|---|
| `server/discover` | modern | `DiscoverResult`: resultType, supportedVersions, capabilities, instructions, ttlMs, cacheScope |
| `initialize` | legacy | protocolVersion, capabilities, serverInfo, instructions |
| `notifications/initialized` | legacy | tidak ada respons |
| `tools/list` | keduanya | daftar tool beserta JSON Schema dan annotations, plus resultType, ttlMs, cacheScope |
| `tools/call` | keduanya | hasil tool |
| `ping` | keduanya | resultType |

### Negosiasi versi

Pada era modern tidak ada handshake. Client mengirim `server/discover` lebih dulu, server membalas `supportedVersions`. Client lalu memilih satu versi dari daftar itu dan membawa versinya di `_meta` setiap request (`io.modelcontextprotocol/protocolVersion`). Request dengan versi yang tidak didukung ditolak dengan `UnsupportedProtocolVersionError` (kode `-32022`).

Pada era legacy, client mengirim `initialize` dengan `protocolVersion`. Server membalas versi yang sama bila memang didukung, karena mekanikanya sama di semua revisi legacy. Versi yang tidak dikenal dijawab dengan revisi legacy tertua yang diimplementasikan.

### Instructions

Field `instructions` diisi di `DiscoverResult` dan `InitializeResult`. Isinya ringkasan aturan pakai memory, supaya agent memakai tool dengan benar tanpa diberi tahu lewat file aturan terpisah. Claude Code membaca field ini dan menyuntikkannya ke context sesi.

### Annotations

Setiap tool punya `annotations` berisi `readOnlyHint`, `destructiveHint`, dan `openWorldHint`. `memory_recall` ditandai read-only karena hanya membaca; dua tool lainnya menulis dan tidak ditandai read-only. Client seperti Claude Code memakai `readOnlyHint` untuk memutuskan apakah sebuah panggilan boleh jalan tanpa meminta permission.

### Error

Tool execution error, yaitu kesalahan yang bisa diperbaiki model dengan mengubah argumen (title kosong, kind tidak dikenal, id tidak ada), dilaporkan di dalam result dengan `isError: true`. Isi `content` sampai ke model supaya model bisa memperbaiki panggilan dan mengulang. Protocol error, yaitu masalah pada struktur request itu sendiri, tetap memakai JSON-RPC error.

### Tools

**`memory_recall`**

| Input | Tipe | Default |
|---|---|---|
| `query` | string | wajib |
| `limit` | integer | 5 |
| `tokens` | integer | 600 |
| `scope` | `all` \| `project` \| `global` | `all` |
| `full` | boolean | false |

Output: `content` dengan satu blok `text`. Format tiap baris:

```
- [decision] pakai Go bukan Rust (id RJXJFTC3, score 1.85, scope project)
  keputusan user 2026-11-21
```

**`memory_remember`**

| Input | Tipe | Default |
|---|---|---|
| `title` | string | wajib |
| `body` | string | kosong |
| `kind` | salah satu dari 8 jenis | `fact` |
| `tags` | array string | kosong |
| `scope` | `project` \| `global` | `project` |
| `fundamental` | bool | `false` |

Output: `saved <id> (<kind>, scope <scope>)`.

**`memory_feedback`**

| Input | Tipe | Default |
|---|---|---|
| `id` | string | wajib |
| `outcome` | `useful` \| `dead_end` \| `corrected` | wajib |
| `correction` | string | kosong |

Output: `<id> -> status <status>, score <score>`.

**`code_explore`**

| Input | Tipe | Default |
|---|---|---|
| `query` | string | wajib |
| `path` | string | project aktif |
| `limit` | integer | 20 |

Output: `content` dengan satu blok `text`. Isinya source simbol yang cocok dikelompokkan per file, siapa yang memanggilnya, dan radius dampak. Source dipotong 60 baris per simbol; bagian yang terpotong ditandai supaya agent tahu harus membuka file-nya.

Kalau index belum ada, hasilnya adalah tool execution error dengan pesan yang menyebut perintahnya, bukan protocol error.

**`code_index`**

| Input | Tipe | Default |
|---|---|---|
| `path` | string | project aktif |
| `max_files` | integer | 0 |
| `no_doc` | boolean | false |

Output: `indexed <root>: <packages> packages, <files> files, <symbols> symbols, <edges> edges (<n> files changed) in <durasi>`.

### Contoh

```json
{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"memory_recall","arguments":{"query":"keputusan go"}}}
```

## Model data

### Item

| Field | Tipe | Arti |
|---|---|---|
| `id` | string | 8 karakter, stable |
| `kind` | Kind | jenis item |
| `title` | string | satu kalimat, wajib, maks 120 byte |
| `body` | string | detail, maks 32 KB |
| `tags` | []string | lowercase, maks 8 |
| `scope` | `global` \| `project` | scope penyimpanan |
| `source` | string | `cli`, `mcp`, atau asal lain |
| `status` | Status | hasil derivasi dari signal |
| `score` | float | signed usefulness score, time-decayed |
| `use_count` | int | kali dipanggil |
| `created_at`, `updated_at`, `last_used` | time | unix seconds |
| `fundamental` | bool | ilmu yang berlaku lintas project dan lintas tahun, prune tidak pernah membuangnya |

### Kind

| Kind | Arti |
|---|---|
| `fact` | sesuatu yang diketahui tentang project, konfigurasi, atau lingkungan kerja |
| `decision` | pilihan yang sudah diambil, beserta alasannya |
| `procedure` | urutan langkah yang bisa dijalankan ulang |
| `preference` | cara user ingin dikerjakan, berlaku lintas percakapan |
| `lesson` | apa yang dipetik dari sebuah kegagalan |
| `dead_end` | jalan yang sudah dicoba dan tidak berhasil |
| `correction` | item yang menggantikan jawaban sebelumnya yang salah |
| `reference` | bahan sumber yang dibaca agent: dokumentasi, spesifikasi, URL, atau kutipan yang diperkirakan akan dipakai lagi |

Kind hanya penanda. Perilaku retrieval, scoring, dan dedupe sama untuk semua jenis.

### Status

| Status | Arti |
|---|---|
| `tentative` | belum terkonfirmasi, satu sumber saja |
| `preferred` | minimal 2 sumber berbeda memberi sinyal `useful` |
| `contested` | ada sinyal positif dan negatif |
| `dead_end` | hanya sinyal negatif `dead_end` |
| `corrected` | hanya sinyal negatif `corrected` |
| `archived` | item yang diarsipkan |

### Outcome signal

| Outcome | Weight | Arti |
|---|---|---|
| `useful` | +1 | item membantu |
| `dead_end` | -1 | item tidak membantu, jangan diulang |
| `corrected` | -1.5 | item salah, ada jawaban yang benar |

Skor item: `sum(weight * 0.5 ^ (umur_hari / 30))`, dibulatkan 9 digit desimal supaya urutan stabil lintas platform.

### Skema SQLite

Tabel `items`, `signals`, `relations`, `embeddings`, plus dua virtual table FTS5:

| Virtual table | Tokenizer | Isi | Dipakai saat |
|---|---|---|---|
| `items_fts` | `porter unicode61 remove_diacritics 2` | title, body, tags | pencarian utama |
| `items_tri` | `trigram` | title, body | fallback, kalau `items_fts` tidak menemukan apa-apa |

Keduanya external-content (`content='items'`) dengan tiga trigger sinkron insert/update/delete.

`items_tri` ada karena FTS5 berbasis token butuh kecocokan token utuh, jadi query prefix seperti `pool` tidak menemukan `pooling`. Trigram menutup celah itu tanpa menambah dependency.

`embeddings` sengaja dibuat lebih awal dan default kosong. Percakapan internal 2026-11-24 memutuskan aimem tetap memakai retrieval lexical tanpa model embedding, jadi tabel ini tidak pernah diisi. Tabelnya dipertahankan supaya skema tidak perlu migrasi kalau keputusannya berubah.

### Skema index kode

Index kode punya database sendiri di `<project-root>/.aimem/code.db`, terpisah dari `data.db`. Alasannya siklus hidup: index mati pada tiap commit dan boleh dibuang tanpa risiko, sedangkan memory berisi data yang tak boleh hilang. `prune` memory karena itu tidak pernah menyentuh index kode.

| Tabel | Isi |
|---|---|
| `code_symbols` | satu baris per simbol: id, kind, nama, qualified name, file, baris, signature, doc comment |
| `code_edges` | satu baris per panggilan: src, dst, kind, file, baris |
| `code_files` | content hash, ukuran, dan waktu modifikasi tiap file ter-index |
| `code_meta` | metadata index, termasuk `root` dan `indexed_at` |
| `code_symbols_fts` | virtual table FTS5, tokenizer sama dengan `items_fts` |

Symbol id memakai import path, bukan nama package, supaya dua package dengan nama sama tidak bentrok: `example.com/sample/lib.Greet`.

## Mekanisme belajar

Empat mekanisme membuat store makin tajam seiring pemakaian, tanpa perlu agent melakukan apa pun secara eksplisit:

| Mekanisme | Aturan |
|---|---|
| Reinforcement | Setiap recall menambah `0,15` ke skor item, dengan half-life 45 hari dan plafon total 1,5. Bukti lemah, jadi tidak bisa mengalahkan item yang sudah terkonfirmasi. |
| Decay | Bobot outcome dan reinforcement sama-sama meluruh. Half-life outcome 30 hari, reinforcement 45 hari. |
| Deduplikasi | `remember` menghitung similarity (Jaccard dari token, digabung containment) antara judul+body baru dan item yang ada. Di atas 0,75 item tidak disimpan dan duplikatnya dilaporkan. Pencarian mencakup kedua scope, scope project lebih dulu, jadi satu fakta yang tersimpan di global dan di project tidak muncul dua kali dari satu recall. |
| Promosi | Item project yang dikonfirmasi oleh minimal 2 sumber berbeda dan sudah dipanggil minimal 2 kali Become kandidat promosi ke scope global. `aimem promote <id>` memindahkannya, termasuk riwayat signalnya. |

Reinforcement diterapkan saat recall, jadi `use_count` dan `last_used` selalu mencerminkan pemakaian nyata.

## Query safety

Query user tidak pernah masuk `MATCH` sebagai string mentah. Pipeline: normalisasi (lowercase, pisah token, buang stopword) lalu setiap term di-quote dengan FTS5 escaping (`"` internal jadi `""`), digabung dengan `OR`. Query kosong menghasilkan 0 baris, bukan error.

Alasannya: query mentah seperti `go-build`, `a:b`, atau `(cache` memicu SQL error di parser FTS5. Sudah diverifikasi lewat spike FTS5 pure-Go.

Query natural language yang tidak berbagi token utuh dengan isi memory (mis. "bahasa apa yang dipakai" untuk memory yang berisi "dibangun dengan Go") **tidak** ditemukan oleh retrieval lexical. Ini batas yang diketahui dan disepakati, bukan bug: aimem memakai retrieval lexical saja, tanpa model embedding. Praktisnya, tulis query dengan kata kunci yang ada di body item, dalam bahasa Inggris.

## Biaya storage dan token

Diukur dengan 200 item decision bertipe sama (judul ~60 byte, body ~200 byte):

| Ukuran | Nilai |
|---|---|
| Ukuran database | 504 KB untuk 200 item, sekitar 2,5 KB per item |
| Output recall (5 item, budget 600 token) | sekitar 1,4 KB, sekitar 350 token |
| Database kosong | 94 KB (page size minimum SQLite) |

Batas yang membatasi pertumbuhan:

| Batas | Nilai |
|---|---|
| Body per item | 32768 byte |
| Judul per item | 120 byte |
| Tag per item | 8 |
| Item tak terpakai | dibuang `aimem prune` setelah 180 hari |
| Item non fundamental yang tidak dipanggil lagi | dibuang `aimem prune` setelah 1825 hari (lima tahun) |
| Signal lama | dibuang `aimem prune` setelah 365 hari |
| Ruam kosong | dikembalikan `auto_vacuum=INCREMENTAL` + `PRAGMA incremental_vacuum` |
| Item fundamental | tidak pernah dibuang prune, berapa pun umurnya |
| Item yang dipakai | `use_count` naik, `last_used` diperbarui, jadi prune tidak menyentuh yang aktif |

`aimem mark <id>...` mengeset flag fundamental pada item yang sudah ada, dan `aimem mark --clear <id>...` mengosongkannya. Dipakai saat sebuah knowledge ternyata fundamental belakangan, misalnya aturan global yang wajib dipatuhi setiap sesi.

Item yang dihapus diprune berdasarkan `use_count = 0`, jadi item yang pernah dipakai recall tidak hilang hanya karena tidak dipakai dalam 180 hari. Setelah 1825 hari tanpa dipanggil, item non fundamental ikut dibuang: kalau tidak pernah dibutuhkan lagi, storage-nya tidak layak. Item fundamental dikecualikan dari dua aturan ini, jadi ilmu yang berlaku lintas project dan lintas tahun tetap tersimpan.

Body 32 KB dilimitasi supaya satu item tidak bisa memakan seluruh storage. Biaya riilnya tetap di body yang benar-benar panjang: database 200 item dengan body ~200 byte tetap sekitar 504 KB. Body besar juga dipotong saat recall: satu item mendapat paling banyak seperempat budget token untuk bodinya, jadi satu item raksasa tidak crowd out kandidat lain dan agent tetap melihat beberapa hasil. Bagian yang muat dikembalikan, sisanya ditandai `truncated`; teks penuhnya tetap ada dan bisa dibaca dengan `aimem show <id>`.

Pencarian memberi bobot lebih pada title daripada body: title menyatakan apa isi item, body hanya menyebutnya di tengah. Jadi query yang cocok dengan title item naik ke peringkat di atas item yang cuma memancing kata yang sama di body.

Skema database punya kolom `fundamental`. Database lama tanpa kolom itu dimigrasi otomatis saat binary dibuka: kolom ditambahkan dengan nilai default 0, jadi data yang sudah ada tetap utuh.
