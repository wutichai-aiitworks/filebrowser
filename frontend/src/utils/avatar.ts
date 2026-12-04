/**
 * The letter shown in a user's avatar disc: the first letter or digit of
 * the username, upper-cased. Leading punctuation (e.g. "_svc", "@ops") is
 * skipped; a name with none falls back to a neutral "?".
 */
export function avatarInitial(username?: string | null): string {
  const match = /[\p{L}\p{N}]/u.exec(username ?? "");
  return match ? match[0].toLocaleUpperCase() : "?";
}
