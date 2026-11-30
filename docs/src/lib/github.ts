export interface GitHubAsset {
    name: string;
    browser_download_url: string;
    size: number;
}

export interface GitHubRelease {
    tag_name: string;
    name: string | null;
    html_url: string;
    published_at: string;
    body: string | null;
    assets: GitHubAsset[];
}

function parseRepoUrl(repoUrl: string): { owner: string; repo: string } {
    // Handle shorthand "owner/repo" or full URLs (https://github.com/owner/repo)
    const normalized = repoUrl.includes("://")
        ? repoUrl
        : `https://github.com/${repoUrl.replace(/^\/+/, "")}`;

    const parsed = new URL(normalized);
    if (parsed.hostname !== "github.com" && parsed.hostname !== "www.github.com") {
        throw new Error(`Invalid GitHub URL: ${repoUrl}`);
    }

    const [owner, rawRepo] = parsed.pathname.split("/").filter(Boolean);
    if (!owner || !rawRepo) {
        throw new Error(`Could not extract owner and repo from URL: ${repoUrl}`);
    }

    return {
        owner,
        repo: rawRepo.replace(/\.git$/, ""),
    };
}

export async function getLatestReleaseFromUrl(
    repoUrl: string,
    token?: string
): Promise<GitHubRelease> {
    const { owner, repo } = parseRepoUrl(repoUrl);
    const apiUrl = `https://api.github.com/repos/${owner}/${repo}/releases/latest`;

    const headers: Record<string, string> = {
        Accept: "application/vnd.github+json",
        "X-GitHub-Api-Version": "2022-11-28",
        "User-Agent": "ts-release-fetcher",
    };

    if (token) {
        headers.Authorization = `Bearer ${token}`;
    }

    const response = await fetch(apiUrl, { headers });

    if (!response.ok) {
        throw new Error(
            `GitHub API error (${response.status}): ${await response.text()}`
        );
    }

    return (await response.json()) as GitHubRelease;
}