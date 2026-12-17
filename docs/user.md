# Panduan Pengguna

Dengan aplikasi kecil ini (namanya Connector), MIRA bisa bekerja di jendela ibisOffice yang terbuka di laptop Anda. Anda bisa melihat perubahannya langsung. Anda tidak perlu mengatur jaringan apa pun.

Cukup 4 langkah.

## Langkah 1. Pasang dan buka Connector

1. Minta file Connector dari admin:
   - Windows: `connector-windows-amd64.exe`
   - Mac (Intel dan Apple Silicon): `ibis-connector-mac.zip`
2. Buka filenya. Ikon kecil akan muncul di baris menu (Mac) atau di dekat jam (Windows).
   - **Mac:** klik dua kali `ibis-connector-mac.zip` untuk membukanya. Seret `ibis-connector` ke folder **Applications**. Aplikasi ini belum ditandatangani Apple, jadi Mac akan menolak saat pertama dibuka. Lakukan ini sekali saja: di Finder, **klik kanan** `ibis-connector`, pilih **Open**, lalu klik **Open** lagi di jendela peringatan. Jika masih ditolak: buka **System Settings > Privacy & Security**, cari pesan tentang ibis-connector, lalu klik **Open Anyway**. Aplikasi ini tidak punya ikon di Dock, hanya ikon di baris menu.
3. Buka juga aplikasi **ibisOffice** dan biarkan tetap terbuka.

## Langkah 2. Masukkan kode dari admin

1. Minta dua hal dari admin: **kode 6 angka** dan **alamat server** (contoh: `https://relay.example.com`). Kode ini berlaku 10 menit dan hanya bisa dipakai sekali.
2. Klik ikon Connector, lalu pilih **Pair with code...**.
3. Jika diminta alamat server (Relay URL), ketik alamat dari admin, lalu klik OK.
4. Ketik 6 angka itu, lalu klik OK.

Anda hanya perlu melakukan ini satu kali.

## Langkah 3. Pilih folder kerja

1. Klik ikon Connector, lalu pilih **Choose folder...**.
2. Pilih folder yang boleh dipakai ibisOffice dan MIRA.

MIRA hanya bisa membuka file di folder ini. Folder lain tidak bisa disentuh.

## Langkah 4. Pasang di MIRA

Connector sudah menyiapkan data untuk MIRA. Anda tinggal menempelkannya.

1. Klik ikon Connector, lalu pilih **Copy MIRA setup**. (Setelah Langkah 2, ini juga sudah otomatis tersalin.)
2. Buka **MIRA**, lalu masuk ke **MCP Servers**.
3. Klik **Add server**.
4. Isi dan tempel tiap baris dari hasil salinan tadi:
   - **Name**: contoh `ibis_laptop`
   - **Transport**: `http`
   - **URL**: alamat yang tersalin
   - **Auth token**: token yang tersalin
5. Simpan.

Token ini rahasia dan khusus untuk laptop ini. Jangan kirim ke orang lain.

Selesai. Sekarang minta MIRA bekerja di ibisOffice.

Tips:

- Biarkan **ibisOffice tetap terbuka** selama MIRA bekerja.
- Biarkan Connector tetap berjalan.
- Punya lebih dari satu laptop atau komputer? Pasang Connector di tiap perangkat, minta kode baru ke admin untuk masing-masing, lalu tambahkan **satu server di MIRA untuk tiap perangkat** (contoh `ibis_laptop` dan `ibis_kantor`). Tiap server hanya mengatur perangkatnya sendiri.
- Ingin berhenti sebentar? Klik ikon Connector, lalu matikan pilihan **Connected**. Nyalakan lagi kalau mau lanjut.

## Arti status di ikon

- **Connected**: semuanya siap.
- **ibisOffice not open**: ibisOffice belum dibuka. Buka aplikasinya.
- **Offline**: Connector tidak bisa menghubungi server. Cek internet Anda.
- **Not paired**: Connector belum dipasangkan. Lakukan Langkah 2.
- **Connected** dimatikan oleh Anda: Connector sedang dijeda. Nyalakan lagi di menu ikon.

## Ping dan log

Di menu ikon ada tiga pilihan untuk mengecek masalah:

- **Ping**: mengecek koneksi ke server (Relay) dan ke ibisOffice. Hasilnya tampil di dialog, misalnya `Relay: OK (35 ms)` dan `ibisOffice: OK (12 ms)`. Jika gagal, dialog menulis alasannya. Ping tidak masuk ke log.
- **Show logs**: membuka jendela berisi panggilan terbaru dari MIRA (maksimal 500). Anda bisa melihat MIRA memanggil apa saja. Di Windows, jendela ini butuh WebView2. Jika tidak ada, log dibuka di browser.
- **Open log folder**: membuka folder file log.

Folder log:

- Mac: `~/Library/Application Support/ibis-connector/logs`
- Windows: `%AppData%\ibis-connector\logs`

Isi folder: `calls.jsonl` (panggilan MIRA) dan `connector.log` (log umum). Tiap file diputar saat mencapai 5 MB, dan 2 file lama disimpan.

Yang dicatat: waktu, jenis panggilan, nama tool, argumen singkat (sudah disamarkan), status, lama proses, dan ukuran hasil.

Yang tidak pernah dicatat: token, rahasia, dan isi hasil lengkap. Teks yang mirip token diganti dengan `***`.

## Mulai otomatis

Di menu ikon ada pilihan **Start at login** untuk menjalankan Connector saat Anda masuk ke komputer. Nyalakan pilihan ini supaya Anda tidak perlu membukanya lagi.

## Jika ada masalah

- Kode ditolak: kodenya sudah lewat 10 menit, sudah dipakai, atau salah ketik. Minta kode baru ke admin.
- MIRA bilang laptop offline: pastikan Connector berjalan dan statusnya Connected.
- Tidak ada yang berubah di ibisOffice: pastikan ibisOffice terbuka.
- MIRA bilang tidak diizinkan (401): token di MIRA salah atau sudah dicabut. Klik **Copy MIRA setup** lagi lalu tempel ulang. Jika masih gagal, minta kode baru ke admin.
- Mac: ikon tidak terlihat di baris menu? Di MacBook dengan notch, ikon bisa tertutup jika baris menu penuh. Tutup beberapa aplikasi baris menu, atau buka **System Settings > Menu Bar** dan izinkan ibis-connector.
- Tidak yakin apa yang salah? Pilih **Ping** untuk cek koneksi, lalu **Show logs** untuk melihat panggilan MIRA terakhir.
- Untuk berhenti, pilih **Quit** di menu ikon.
