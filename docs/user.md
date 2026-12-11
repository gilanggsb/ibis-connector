# Panduan Pengguna

Dengan aplikasi kecil ini (namanya Connector), MIRA bisa bekerja di jendela ibisOffice yang terbuka di laptop Anda. Anda bisa melihat perubahannya langsung. Anda tidak perlu mengatur jaringan apa pun.

Cukup 3 langkah.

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

Selesai. Sekarang minta MIRA bekerja di ibisOffice.

## Arti status di ikon

- **Connected**: semuanya siap.
- **ibisOffice not open**: ibisOffice belum dibuka. Buka aplikasinya.
- **Offline**: Connector tidak bisa menghubungi server. Cek internet Anda.
- **Not paired**: Connector belum dipasangkan. Lakukan Langkah 2.

## Mulai otomatis

Di menu ikon ada pilihan **Start at login** untuk menjalankan Connector saat Anda masuk ke komputer. Nyalakan pilihan ini supaya Anda tidak perlu membukanya lagi.

## Jika ada masalah

- Kode ditolak: kodenya sudah lewat 10 menit, sudah dipakai, atau salah ketik. Minta kode baru ke admin.
- MIRA bilang laptop offline: pastikan Connector berjalan dan statusnya Connected.
- Tidak ada yang berubah di ibisOffice: pastikan ibisOffice terbuka.
- Untuk berhenti, pilih **Quit** di menu ikon.
