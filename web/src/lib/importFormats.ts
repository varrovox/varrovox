export const ACCEPTED_AUDIO_EXTENSIONS =
  '.m4b,.m4a,.mp3,.opus,.flac,.ogg,.oga,.wav,.aac,.wma';

export const ACCEPTED_COVER_EXTENSIONS = '.jpg,.jpeg,.png,.webp';

export const ACCEPTED_AUDIO_AND_COVER_EXTENSIONS =
  `${ACCEPTED_AUDIO_EXTENSIONS},${ACCEPTED_COVER_EXTENSIONS}`;

export const ACCEPTED_EBOOK_EXTENSIONS =
  '.epub,.azw3,.kf8,.mobi,.fb2,.docx,.md,.markdown,.txt,.html,.htm,.rtf,.pdf';

export const ACCEPTED_IMPORT_EXTENSIONS =
  `${ACCEPTED_EBOOK_EXTENSIONS},${ACCEPTED_AUDIO_EXTENSIONS},${ACCEPTED_COVER_EXTENSIONS}`;

const EBOOK_EXT_RE = /\.(epub|azw3|kf8|mobi|fb2|docx|md|markdown|txt|html?|rtf|pdf)$/i;
const STRICT_EBOOK_EXT_RE = /\.(epub|azw3|kf8|mobi|fb2)$/i;
const PDF_EXT_RE = /\.pdf$/i;
export const AUDIO_EXT_RE = /\.(m4b|m4a|mp3|opus|flac|ogg|oga|wav|aac|wma)$/i;
const COVER_EXT_RE = /\.(jpe?g|png|webp)$/i;
const AUDIO_FOLDER_CLUTTER_RE =
  /(?:^|[\s._-])(?:read\s*me|info|notes?|licen[cs]e|changelog|booklet|supplemental|companion|bonus|tracklist|contents|liner[\s._-]*notes|credits|maps?)(?:$|[\s._-])|\.(?:nfo)$/i;

export interface UploadFileLike {
  name: string;
  webkitRelativePath?: string;
}

export interface ClassifiedUpload<T extends UploadFileLike> {
  ebooks: T[];
  audios: T[];
  covers: T[];
  unsupported: T[];
}

export function isSupportedEbookFilename(name: string): boolean {
  return EBOOK_EXT_RE.test(name);
}

export function stripEbookExt(name: string): string {
  return name.replace(EBOOK_EXT_RE, '').trim();
}

export function formatImportNotice(filename: string): string {
  const title = stripEbookExt(filename) || filename;
  if (/\.epub$/i.test(filename)) return `Adding ${title}…`;
  if (PDF_EXT_RE.test(filename)) {
    return `Converting PDF “${title}” for narration — review chapters before rendering…`;
  }
  return `Converting and adding ${title}…`;
}

/**
 * Partition selected/dropped files into ebooks, audio tracks, covers, and unsupported files.
 * When audio tracks are present:
 *  - If any strict ebook (.epub/.azw3/.kf8/.mobi/.fb2) is present, keep only strict ebooks.
 *  - If the drop came from a folder (webkitRelativePath contains '/'), never auto-pair loose
 *    .pdf/.txt/.html/.md documents alongside audio tracks (avoids companion booklets hijacking).
 *  - Otherwise (explicit flat multi-file selection alongside audio), ignore obvious companion
 *    clutter filenames like "Supplemental Material.pdf" or "00 - Tracklist.txt".
 */
export function classifyUploadFiles<T extends UploadFileLike>(files: readonly T[]): ClassifiedUpload<T> {
  const audios = files.filter((f) => AUDIO_EXT_RE.test(f.name));
  const covers = files.filter((f) => COVER_EXT_RE.test(f.name));
  let ebooks = files.filter((f) => EBOOK_EXT_RE.test(f.name));
  const unsupported = files.filter(
    (f) => !EBOOK_EXT_RE.test(f.name) && !AUDIO_EXT_RE.test(f.name) && !COVER_EXT_RE.test(f.name)
  );

  if (audios.length > 0 && ebooks.length > 0) {
    const strict = ebooks.filter((f) => STRICT_EBOOK_EXT_RE.test(f.name));
    if (strict.length > 0) {
      ebooks = strict;
    } else {
      const fromFolderDrop = files.some((f) => Boolean(f.webkitRelativePath && f.webkitRelativePath.includes('/')));
      if (fromFolderDrop) {
        ebooks = [];
      } else {
        ebooks = ebooks.filter((f) => !AUDIO_FOLDER_CLUTTER_RE.test(stripEbookExt(f.name)));
      }
    }
  }

  return { ebooks, audios, covers, unsupported };
}
