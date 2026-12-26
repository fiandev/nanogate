// @ts-check
import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import pagePlugin from "@pelagornis/page";
import { name, author } from "./package.json" with { type: "json" };

export default defineConfig({
  integrations: [
    starlight({
      title: name,
      description: 'One simple hub that connects all your AI tools without slowing down your computer.',
      defaultLocale: 'root',
      locales: {
        root: {
          label: 'English',
          lang: 'en',
        },
        id: {
          label: 'Bahasa Indonesia',
          lang: 'id',
        },
      },
      favicon: '/assets/favicon-32x32.png', // Opsional: menimpa favicon SVG default Starlight
      head: [
        {
          tag: 'script',
          attrs: { type: 'module', src: '/mermaid.js' },
        },
        {
          tag: 'script',
          attrs: { type: 'module', src: '/version.js' },
        },
        // Favicon & Manifest
        {
          tag: 'link',
          attrs: {
            rel: 'apple-touch-icon',
            sizes: '180x180',
            href: '/assets/apple-touch-icon.png',
          },
        },
        {
          tag: 'link',
          attrs: {
            rel: 'icon',
            type: 'image/png',
            sizes: '32x32',
            href: '/assets/favicon-32x32.png',
          },
        },
        {
          tag: 'link',
          attrs: {
            rel: 'icon',
            type: 'image/png',
            sizes: '16x16',
            href: '/assets/favicon-16x16.png',
          },
        },
        {
          tag: 'link',
          attrs: {
            rel: 'manifest',
            href: '/site.webmanifest',
          },
        },
        // Open Graph Image
        {
          tag: 'meta',
          attrs: {
            property: 'og:image',
            content: '/assets/thumb_nanogate.jpg', // Ganti dengan URL gambar Anda
          },
        },
        // Opsional: Twitter / X Card agar preview gambar tampil besar
        {
          tag: 'meta',
          attrs: {
            name: 'twitter:card',
            content: 'summary_large_image',
          },
        },
        {
          tag: 'meta',
          attrs: {
            name: 'twitter:image',
            content: '/assets/thumb_nanogate.jpg', // Ganti dengan URL gambar Anda
          },
        },
      ],
      social: [
        { icon: 'github', label: 'GitHub', href: 'https://github.com/fiandev/nanogate' },
      ],
      plugins: [
        pagePlugin({
          siteTitle: name,
          navigation: [
            { href: "/getting-started/", label: "Getting started" },
            { href: "/concepts/architecture/", label: "Concepts" },
            { href: "/guides/stdio-mode/", label: "Guides" },
            { href: "/reference/configuration/", label: "Reference" },
            { href: "/roadmap/", label: "Roadmap" },
          ],
          footerText: `© ${new Date().getFullYear()} ${name} ~ ${author}`
        }),
      ],
      sidebar: [
        {
          label: 'Start here',
          translations: { id: 'Mulai di sini' },
          items: [
            { slug: 'getting-started' },
            { slug: 'installation' },
          ],
        },
        {
          label: 'Concepts',
          translations: { id: 'Konsep' },
          items: [
            { slug: 'concepts/architecture' },
            { slug: 'concepts/ram-optimization' },
            { slug: 'concepts/namespacing' },
          ],
        },
        {
          label: 'Guides',
          translations: { id: 'Panduan' },
          items: [
            { slug: 'guides/stdio-mode' },
            { slug: 'guides/http-mode' },
            { slug: 'guides/adding-servers' },
            { slug: 'guides/environments' },
            { slug: 'guides/security' },
            { slug: 'guides/skills' },
            { slug: 'guides/troubleshooting' },
          ],
        },
        {
          label: 'Reference',
          translations: { id: 'Referensi' },
          items: [
            { slug: 'reference/configuration' },
            { slug: 'reference/cli' },
            { slug: 'reference/logs' },
          ],
        },
        { slug: 'roadmap' },
      ],
    }),
  ],
});
