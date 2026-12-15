import { api, type JobRow } from './api';
import {
  AUDIO_EXT_RE,
  classifyUploadFiles,
  formatImportNotice,
  stripEbookExt,
} from './importFormats';

export {
  ACCEPTED_EBOOK_EXTENSIONS,
  ACCEPTED_IMPORT_EXTENSIONS,
  AUDIO_EXT_RE,
  COVER_EXT_RE,
  EBOOK_EXT_RE,
  PDF_EXT_RE,
  STRICT_EBOOK_EXT_RE,
  classifyUploadFiles,
  formatImportNotice,
  isSupportedEbookFilename,
  stripEbookExt,
} from './importFormats';

export interface ImportFilesCallbacks {
  onStart?: () => void;
  onProgress?: (label: string) => void;
  onJobCreated?: (job: JobRow) => void;
  onNotify: (msg: string, isErr?: boolean) => void;
  onDone?: () => void;
}

/**
 * Upload ebooks (EPUB, AZW3/MOBI/FB2, prose documents, or PDF), audiobooks, or paired
 * ebook + audiobook + cover files to the server.
 * Preserves the fast single-request ebook path and 32 MB chunked upload path for audio.
 */
export async function uploadBookFiles(
  files: FileList | readonly File[] | null,
  callbacks: ImportFilesCallbacks
): Promise<boolean> {
  if (!files || files.length === 0) return false;
  const { ebooks, audios, covers, unsupported } = classifyUploadFiles(Array.from(files));
  for (const f of unsupported) {
    callbacks.onNotify(`Skipped ${f.name} — unsupported file format`, true);
  }
  if (ebooks.length === 0 && audios.length === 0) {
    callbacks.onDone?.();
    return false;
  }

  callbacks.onStart?.();
  callbacks.onProgress?.('');
  let started = false;
  try {
    if (audios.length === 0) {
      // Ebook / document / PDF-only upload (fast single-request path)
      for (const f of ebooks) {
        try {
          const job = await api.importBook(f);
          callbacks.onJobCreated?.(job);
          callbacks.onNotify(formatImportNotice(f.name));
          started = true;
        } catch (e: any) {
          callbacks.onNotify(`${f.name}: ${e.message || 'Import failed'}`, true);
        }
      }
      return started;
    }

    if (ebooks.length > 1) {
      callbacks.onNotify('Drop one ebook at a time when pairing with audiobook files.', true);
      return false;
    }

    // Audiobook-only or paired ebook + audiobook: stream in 32 MB chunks
    const bundle = [...ebooks, ...audios, ...covers];
    const relFolder = (audios[0]?.webkitRelativePath || '').split('/').filter(Boolean);
    const sourceTitle =
      ebooks.length === 1
        ? stripEbookExt(ebooks[0].name)
        : relFolder.length > 1
          ? relFolder[0]
          : audios.length === 1
            ? audios[0].name.replace(AUDIO_EXT_RE, '').trim()
            : `${audios[0].name.replace(AUDIO_EXT_RE, '').trim()} (+${audios.length - 1} files)`;
    const uploadId = await api.uploadFilesChunked(bundle, (p) => {
      callbacks.onProgress?.(`Uploading ${p.percent}%…`);
    });
    callbacks.onProgress?.('Starting…');
    const job = await api.importAudio({
      upload_id: uploadId,
      source_title: sourceTitle || undefined,
    });
    callbacks.onJobCreated?.(job);
    if (ebooks.length === 1) {
      callbacks.onNotify(
        `Uploaded ebook + ${audios.length} audio file${audios.length === 1 ? '' : 's'} — syncing in background…`
      );
    } else {
      callbacks.onNotify(`Importing audiobook (${audios.length} file${audios.length === 1 ? '' : 's'})…`);
    }
    return true;
  } catch (e: any) {
    callbacks.onNotify(e?.message || 'Upload failed', true);
    return false;
  } finally {
    callbacks.onProgress?.('');
    callbacks.onDone?.();
  }
}
