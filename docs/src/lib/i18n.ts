export type Locale = 'en' | 'id';

export const LOCALES: { code: Locale; label: string; shortLabel: string; href: string }[] = [
  { code: 'en', label: 'English', shortLabel: 'EN', href: '/' },
  { code: 'id', label: 'Bahasa Indonesia', shortLabel: 'ID', href: '/id/' },
];

export interface LandingCopy {
  metaTitle: string;
  metaDescription: string;
  nav: {
    docs: string;
    concepts: string;
    guides: string;
    reference: string;
    roadmap: string;
    getStarted: string;
  };
  hero: {
    releaseLabel: string;
    headlineLine1: string;
    headlineLine2: string;
    headlineMuted: string;
    lede: string;
    primaryCta: string;
    secondaryCta: string;
    copy: string;
    copied: string;
    copyAriaLabel: string;
  };
  viz: {
    title: string;
    ramUnit: string;
    ariaLabel: string;
    clientLabel: string;
    clientSub: string;
    gateSub: string;
    legendOn: string;
    legendOff: string;
  };
  stats: { value: number; prefix: string; suffix: string; label: string }[];
  problem: {
    eyebrow: string;
    title: string;
    body1: string;
    body2Prefix: string;
    body2Strong1: string;
    body2Middle: string;
    body2Strong2: string;
    body2Suffix: string;
    directLabel: string;
    directNum: string;
    nanogateLabel: string;
    nanogateNum: string;
    note: string;
  };
  features: {
    eyebrow: string;
    title: string;
    subtitle: string;
    items: {
      title: string;
      body: string;
      icon: string;
      span?: 'wide';
    }[];
  };
  steps: {
    eyebrow: string;
    title: string;
    items: {
      k: string;
      title: string;
      body: string;
      code: string;
    }[];
  };
  config: {
    eyebrow: string;
    title: string;
    bodyPrefix: string;
    bodySuffix: string;
    checks: string[];
    cta: string;
  };
  final: {
    title: string;
    subtitle: string;
    primaryCta: string;
    secondaryCta: string;
  };
  footer: {
    gettingStarted: string;
    security: string;
    troubleshooting: string;
    cli: string;
  };
}

export const landingCopy: Record<Locale, LandingCopy> = {
  en: {
    metaTitle: 'NanoGate | All your AI tools, one simple setup',
    metaDescription:
      'Connect dozens of AI tools (files, GitHub, databases, browser) through one simple hub. Tools sleep when idle so your laptop stays fast.',
    nav: {
      docs: 'Docs',
      concepts: 'How it works',
      guides: 'Guides',
      reference: 'Reference',
      roadmap: 'Roadmap',
      getStarted: 'Get started',
    },
    hero: {
      releaseLabel: 'Release',
      headlineLine1: 'All your AI tools.',
      headlineLine2: 'One simple plug.',
      headlineMuted: 'Zero wasted RAM.',
      lede: 'Connect Claude, Cursor, or any AI assistant to dozens of extra tools (files, GitHub, browser, databases) in one setup. Unused tools automatically sleep so your computer stays fast.',
      primaryCta: 'Get started',
      secondaryCta: 'See how it works',
      copy: 'Copy',
      copied: 'Copied',
      copyAriaLabel: 'Copy install command',
    },
    viz: {
      title: 'live tool hub',
      ramUnit: 'MB used',
      ariaLabel:
        'Your AI app connected through NanoGate to many tools, with only the ones you need turned on',
      clientLabel: 'Your AI app',
      clientSub: 'Claude, Cursor, agents',
      gateSub: 'ready / wake / sleep',
      legendOn: 'awake (in use right now)',
      legendOff: 'sleeping (still ready, 0 MB)',
    },
    stats: [
      { value: 10, prefix: '<', suffix: 'ms', label: 'extra wait per request' },
      { value: 100, prefix: '', suffix: '+', label: 'AI tools supported at once' },
      { value: 50, prefix: '', suffix: '+', label: 'tasks running side by side' },
      { value: 0, prefix: '', suffix: '', label: 'idle tools hogging memory' },
    ],
    problem: {
      eyebrow: 'Why this matters',
      title: 'Adding 50 AI tools shouldn’t freeze your laptop.',
      body1:
        'Normally, every tool you add to your AI app opens its own background program — just like leaving 50 heavy browser tabs open all day. Even if you only need two tools right now, all 50 keep eating your RAM.',
      body2Prefix: 'NanoGate keeps every tool ',
      body2Strong1: 'ready on your list',
      body2Middle: ' while letting unused ones ',
      body2Strong2: 'turn off and save memory',
      body2Suffix: '.',
      directLabel: 'Without NanoGate',
      directNum: '50 apps running',
      nanogateLabel: 'With NanoGate',
      nanogateNum: 'hub + 3 awake',
      note: 'Example view. How much memory you save depends on which tools you add and how often your AI uses them.',
    },
    features: {
      eyebrow: 'What you get',
      title: 'Powerful AI tools without the slowdown.',
      subtitle:
        'Think of NanoGate as a smart power strip for your AI: everything stays plugged in, and power only flows to the tool you’re actually using.',
      items: [
        {
          title: 'Wakes up only when needed',
          body: 'Tools don’t all launch when you open your AI app. Each tool starts up only at the exact moment your AI asks to use it.',
          icon: '<path d="M4.5 16.5c-1.5 1.26-2 5-2 5s3.74-.5 5-2c.71-.84.7-2.13-.09-2.91a2.18 2.18 0 0 0-2.91-.09z"/><path d="m12 15-3-3a22 22 0 0 1 2-3.95A12.88 12.88 0 0 1 22 2c0 2.72-.78 7.5-6 11a22.35 22.35 0 0 1-4 2z"/><path d="M9 12H4s.55-3.03 2-4c1.62-1.08 5 0 5 0"/><path d="M12 15v5s3.03-.55 4-2c1.08-1.62 0-5 0-5"/>',
          span: 'wide',
        },
        {
          title: 'Auto-sleeps when idle',
          body: 'Stop using a tool for a few minutes and NanoGate gently closes it to free up memory. Next time you need it, it wakes right back up.',
          icon: '<circle cx="12" cy="12" r="10"/><polyline points="12 6 12 12 16 14"/>',
        },
        {
          title: 'Instant tool list',
          body: 'NanoGate remembers every tool’s name and instructions, so your AI sees what it can do immediately without waking anything up.',
          icon: '<ellipse cx="12" cy="5" rx="9" ry="3"/><path d="M3 5v14a9 3 0 0 0 18 0V5"/><path d="M3 12a9 3 0 0 0 18 0"/>',
        },
        {
          title: 'One glitch won’t crash the rest',
          body: 'If one tool crashes or gets stuck, only that single action fails. NanoGate stays online, keeps all your other tools working, and restarts the broken one next time.',
          icon: '<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/><path d="m9 12 2 2 4-4"/>',
          span: 'wide',
        },
        {
          title: 'Local & online tools together',
          body: 'Mix tools that run on your own laptop with online tools hosted in the cloud — your AI sees all of them in one single connection.',
          icon: '<path d="M2 18h1.4c1.3 0 2.5-.6 3.3-1.7l6.1-8.6c.7-1.1 2-1.7 3.3-1.7H22"/><path d="m18 2 4 4-4 4"/><path d="M2 6h1.9c1.5 0 2.9.9 3.6 2.2"/><path d="M22 18h-5.9c-1.3 0-2.6-.7-3.3-1.8l-.5-.8"/><path d="m18 14 4 4-4 4"/>',
          span: 'wide',
        },
        {
          title: 'No confusing duplicate names',
          body: 'Have two tools both named "search"? NanoGate adds clear labels automatically (like fs_ or gh_) so your AI always picks the right one.',
          icon: '<path d="M19.439 7.85c-.049.322.059.648.289.878l1.568 1.568c.47.47.706 1.087.706 1.704s-.235 1.233-.706 1.704l-1.611 1.611a.98.98 0 0 1-.837.276c-.47-.07-.802-.48-.968-.925a2.501 2.501 0 1 0-3.214 3.214c.446.166.855.497.925.968a.979.979 0 0 1-.276.837l-1.61 1.61a2.404 2.404 0 0 1-1.705.707 2.402 2.402 0 0 1-1.704-.706l-1.568-1.568a1.026 1.026 0 0 0-.877-.29c-.493.074-.84.504-1.02.968a2.5 2.5 0 1 1-3.237-3.237c.464-.18.894-.527.967-1.02a1.026 1.026 0 0 0-.289-.877l-1.568-1.568A2.402 2.402 0 0 1 1.998 12c0-.617.236-1.234.706-1.704L4.23 8.77c.24-.24.581-.353.917-.303.515.077.877.528 1.073 1.01a2.5 2.5 0 1 0 3.259-3.259c-.482-.196-.933-.558-1.01-1.073-.05-.336.062-.676.303-.917l1.525-1.525A2.402 2.402 0 0 1 12 1.998c.617 0 1.234.236 1.704.706l1.568 1.568c.23.23.556.338.877.29.493-.074.84-.504 1.02-.968a2.5 2.5 0 1 1 3.237 3.237c-.464.18-.894.527-.967 1.02Z"/>',
        },
      ],
    },
    steps: {
      eyebrow: 'How it works',
      title: 'Three simple steps, all automatic.',
      items: [
        {
          k: '01',
          title: 'Memorize the menu',
          body: 'When NanoGate starts, it checks each tool once and saves its menu of skills in memory — like reading a restaurant menu before ordering.',
          code: 'saved: files, github, browser, db',
        },
        {
          k: '02',
          title: 'Wake on demand',
          body: 'When your AI asks to read a file or check GitHub, NanoGate wakes up only that tool, runs the task, and sends the answer right back.',
          code: 'fs_read_file → local_filesystem',
        },
        {
          k: '03',
          title: 'Sleep to save RAM',
          body: 'After 5 minutes with no requests (you can change this time), NanoGate puts the tool back to sleep. It stays visible on the menu, using 0 MB.',
          code: 'idle 300s → sleep, RAM freed',
        },
      ],
    },
    config: {
      eyebrow: 'Simple setup',
      title: 'One readable list for all your tools.',
      bodyPrefix:
        'List your tools in a single plain-text file, connect your AI app to NanoGate, and you’re done. Passwords and API keys stay out of the file using ',
      bodySuffix: ' placeholders loaded securely when it runs.',
      checks: [
        'Works with both local and online AI tools',
        'Optional password/API-key protection for online mode',
        'Easy custom prefixes so tool names never clash',
        'Changes to your tool list apply without restarting',
      ],
      cta: 'Configuration guide →',
    },
    final: {
      title: 'Give your AI every tool, without slowing down your computer.',
      subtitle:
        'Install NanoGate in under a minute and connect your AI assistant with one simple setup.',
      primaryCta: 'Read the quickstart',
      secondaryCta: 'Star on GitHub',
    },
    footer: {
      gettingStarted: 'Getting started',
      security: 'Security',
      troubleshooting: 'Troubleshooting',
      cli: 'CLI',
    },
  },
  id: {
    metaTitle: 'NanoGate | Semua tool AI kamu dalam satu pengaturan',
    metaDescription:
      'Sambungkan puluhan tool AI (file, GitHub, database, browser) lewat satu pusat yang praktis. Tool otomatis istirahat saat tidak dipakai supaya laptop tetap kencang.',
    nav: {
      docs: 'Dokumentasi',
      concepts: 'Cara kerja',
      guides: 'Panduan',
      reference: 'Referensi',
      roadmap: 'Peta jalan',
      getStarted: 'Mulai sekarang',
    },
    hero: {
      releaseLabel: 'Rilis',
      headlineLine1: 'Semua tool AI kamu.',
      headlineLine2: 'Satu colokan.',
      headlineMuted: 'RAM tetap lega.',
      lede: 'Sambungkan Claude, Cursor, atau asisten AI favoritmu ke puluhan tool tambahan (file, GitHub, browser, database) cukup lewat satu pengaturan. Tool yang lagi menganggur otomatis istirahat supaya laptop tidak lemot.',
      primaryCta: 'Mulai sekarang',
      secondaryCta: 'Lihat cara kerjanya',
      copy: 'Salin',
      copied: 'Tersalin',
      copyAriaLabel: 'Salin perintah instalasi',
    },
    viz: {
      title: 'pusat tool langsung',
      ramUnit: 'MB terpakai',
      ariaLabel:
        'Aplikasi AI kamu terhubung lewat NanoGate ke banyak tool, hanya yang sedang dipakai yang aktif',
      clientLabel: 'Aplikasi AI kamu',
      clientSub: 'Claude, Cursor, agen AI',
      gateSub: 'siap / bangun / tidur',
      legendOn: 'aktif (sedang dipakai)',
      legendOff: 'tidur (tetap siap, 0 MB)',
    },
    stats: [
      { value: 10, prefix: '<', suffix: 'ms', label: 'tambahan waktu per perintah' },
      { value: 100, prefix: '', suffix: '+', label: 'tool AI bisa disambungkan' },
      { value: 50, prefix: '', suffix: '+', label: 'tugas berjalan bersamaan' },
      { value: 0, prefix: '', suffix: '', label: 'tool nganggur yang makan RAM' },
    ],
    problem: {
      eyebrow: 'Kenapa ini penting',
      title: 'Pasang 50 tool AI tidak harus bikin laptop nge-freeze.',
      body1:
        'Biasanya, setiap tool yang kamu pasang langsung membuka program sendiri di latar belakang — mirip seperti membuka 50 tab browser berat sekaligus seharian. Padahal kamu mungkin cuma pakai 2 atau 3 tool, tapi semuanya tetap menghabiskan RAM.',
      body2Prefix: 'NanoGate membuat semua tool tetap ',
      body2Strong1: 'siap di daftar',
      body2Middle: ' sambil mematikan yang menganggur agar ',
      body2Strong2: 'memori laptop tetap hemat',
      body2Suffix: '.',
      directLabel: 'Tanpa NanoGate',
      directNum: '50 aplikasi jalan',
      nanogateLabel: 'Dengan NanoGate',
      nanogateNum: 'pusat + 3 aktif',
      note: 'Hanya ilustrasi. Besarnya hemat RAM tergantung tool apa saja yang kamu pasang dan seberapa sering dipakai AI.',
    },
    features: {
      eyebrow: 'Yang kamu dapatkan',
      title: 'Tool AI lengkap tanpa bikin komputer berat.',
      subtitle:
        'Bayangkan NanoGate seperti stop kontak pintar untuk AI kamu: semua tool tetap tercolok, tapi listriknya cuma mengalir ke tool yang sedang benar-benar dipakai.',
      items: [
        {
          title: 'Bangun hanya saat dibutuhkan',
          body: 'Tidak semua tool langsung menyala saat aplikasi AI dibuka. Setiap tool baru bangun tepat saat AI memintanya bekerja.',
          icon: '<path d="M4.5 16.5c-1.5 1.26-2 5-2 5s3.74-.5 5-2c.71-.84.7-2.13-.09-2.91a2.18 2.18 0 0 0-2.91-.09z"/><path d="m12 15-3-3a22 22 0 0 1 2-3.95A12.88 12.88 0 0 1 22 2c0 2.72-.78 7.5-6 11a22.35 22.35 0 0 1-4 2z"/><path d="M9 12H4s.55-3.03 2-4c1.62-1.08 5 0 5 0"/><path d="M12 15v5s3.03-.55 4-2c1.08-1.62 0-5 0-5"/>',
          span: 'wide',
        },
        {
          title: 'Otomatis tidur saat nganggur',
          body: 'Kalau sebuah tool tidak dipakai beberapa menit, NanoGate menutupnya pelan-pelan supaya RAM lega lagi. Begitu dibutuhkan, langsung menyala lagi.',
          icon: '<circle cx="12" cy="12" r="10"/><polyline points="12 6 12 12 16 14"/>',
        },
        {
          title: 'Daftar tool langsung muncul',
          body: 'NanoGate mengingat nama dan fungsi semua tool, jadi AI langsung tahu apa saja yang tersedia tanpa harus menyalakan semuanya.',
          icon: '<ellipse cx="12" cy="5" rx="9" ry="3"/><path d="M3 5v14a9 3 0 0 0 18 0V5"/><path d="M3 12a9 3 0 0 0 18 0"/>',
        },
        {
          title: 'Satu error tidak bikin semua mati',
          body: 'Kalau satu tool tiba-tiba error atau crash, hanya perintah itu saja yang gagal. NanoGate dan tool lainnya tetap jalan normal, lalu tool yang bermasalah dinyalakan ulang di panggilan berikutnya.',
          icon: '<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/><path d="m9 12 2 2 4-4"/>',
          span: 'wide',
        },
        {
          title: 'Tool lokal & online jadi satu',
          body: 'Gabungkan tool yang ada di laptopmu dengan tool online di internet — semuanya terlihat oleh AI cukup lewat satu koneksi saja.',
          icon: '<path d="M2 18h1.4c1.3 0 2.5-.6 3.3-1.7l6.1-8.6c.7-1.1 2-1.7 3.3-1.7H22"/><path d="m18 2 4 4-4 4"/><path d="M2 6h1.9c1.5 0 2.9.9 3.6 2.2"/><path d="M22 18h-5.9c-1.3 0-2.6-.7-3.3-1.8l-.5-.8"/><path d="m18 14 4 4-4 4"/>',
          span: 'wide',
        },
        {
          title: 'Tidak ada nama tool yang bentrok',
          body: 'Punya dua tool berbeda yang sama-sama bernama "search"? NanoGate otomatis memberi label pembeda (seperti fs_ atau gh_) supaya AI tidak salah pilih.',
          icon: '<path d="M19.439 7.85c-.049.322.059.648.289.878l1.568 1.568c.47.47.706 1.087.706 1.704s-.235 1.233-.706 1.704l-1.611 1.611a.98.98 0 0 1-.837.276c-.47-.07-.802-.48-.968-.925a2.501 2.501 0 1 0-3.214 3.214c.446.166.855.497.925.968a.979.979 0 0 1-.276.837l-1.61 1.61a2.404 2.404 0 0 1-1.705.707 2.402 2.402 0 0 1-1.704-.706l-1.568-1.568a1.026 1.026 0 0 0-.877-.29c-.493.074-.84.504-1.02.968a2.5 2.5 0 1 1-3.237-3.237c.464-.18.894-.527.967-1.02a1.026 1.026 0 0 0-.289-.877l-1.568-1.568A2.402 2.402 0 0 1 1.998 12c0-.617.236-1.234.706-1.704L4.23 8.77c.24-.24.581-.353.917-.303.515.077.877.528 1.073 1.01a2.5 2.5 0 1 0 3.259-3.259c-.482-.196-.933-.558-1.01-1.073-.05-.336.062-.676.303-.917l1.525-1.525A2.402 2.402 0 0 1 12 1.998c.617 0 1.234.236 1.704.706l1.568 1.568c.23.23.556.338.877.29.493-.074.84-.504 1.02-.968a2.5 2.5 0 1 1 3.237 3.237c-.464.18-.894.527-.967 1.02Z"/>',
        },
      ],
    },
    steps: {
      eyebrow: 'Cara kerja',
      title: 'Tiga langkah simpel, semua otomatis.',
      items: [
        {
          k: '01',
          title: 'Catat semua menu',
          body: 'Saat baru menyala, NanoGate mengecek setiap tool sekali saja lalu menyimpan daftar kemampuannya — seperti membaca daftar menu sebelum memesan.',
          code: 'tersimpan: file, github, browser, db',
        },
        {
          k: '02',
          title: 'Bangunkan saat diminta',
          body: 'Begitu AI perlu membaca file atau mengecek GitHub, NanoGate membangunkan tool itu saja, menjalankan tugasnya, lalu mengirim hasilnya.',
          code: 'fs_read_file → local_filesystem',
        },
        {
          k: '03',
          title: 'Tidurkan biar hemat RAM',
          body: 'Setelah 5 menit tidak dipakai (bisa diatur sendiri), NanoGate menidurkan tool tersebut kembali. Namanya tetap ada di menu, tapi makan 0 MB.',
          code: 'nganggur 300s → tidur, RAM lega',
        },
      ],
    },
    config: {
      eyebrow: 'Pengaturan mudah',
      title: 'Cukup satu file daftar yang gampang dibaca.',
      bodyPrefix:
        'Tulis tool apa saja yang kamu mau di satu file teks sederhana, arahkan aplikasi AI kamu ke NanoGate, beres. Password dan API key tidak perlu ditulis langsung — cukup pakai ',
      bodySuffix: ' agar aman saat disimpan.',
      checks: [
        'Bisa dipakai untuk tool lokal maupun online',
        'Dilengkapi perlindungan token/API key untuk mode online',
        'Label awalan bebas diatur agar nama tool tidak bentrok',
        'Ubah daftar tool tanpa perlu restart aplikasi AI',
      ],
      cta: 'Panduan pengaturan →',
    },
    final: {
      title: 'Kasih AI kamu semua tool, tanpa bikin laptop ngos-ngosan.',
      subtitle:
        'Pasang NanoGate kurang dari satu menit dan sambungkan asisten AI kamu cukup lewat satu pengaturan.',
      primaryCta: 'Baca panduan cepat',
      secondaryCta: 'Beri bintang di GitHub',
    },
    footer: {
      gettingStarted: 'Mulai cepat',
      security: 'Keamanan',
      troubleshooting: 'Solusi masalah',
      cli: 'CLI',
    },
  },
};
