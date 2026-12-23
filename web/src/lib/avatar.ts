// initials are the one or two letters that stand for a name: the first
// letters of its first two words, or its first letter.
export function initials(name: string): string {
  const words = name.trim().split(/[\s._-]+/).filter(Boolean);
  const letters = words.length > 1 ? words[0][0] + words[1][0] : (words[0] ?? "?").slice(0, 1);
  return letters.toUpperCase();
}

// The tints of ward's drawing, and four more beside them, tell people and
// apps apart; their letters do too.
const tints = ["tint-1", "tint-2", "tint-3", "tint-4", "tint-5", "tint-6", "tint-7", "tint-8"];

// tintOf is the tint of whatever the key names, always the same one. Names
// are many, so two of them may share one.
export function tintOf(key: string): string {
  const n = [...key].reduce((h, c) => (h * 31 + c.charCodeAt(0)) >>> 0, 7);
  return tints[n % tints.length];
}

// tintAt is the tint of the item in a place, no two alike within eight.
export const tintAt = (place: number) => tints[((place % tints.length) + tints.length) % tints.length];
