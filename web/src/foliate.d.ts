declare module 'foliate-js/view.js';
declare module 'foliate-js/epub.js' {
  export interface EPUBLoader {
    loadText(name: string): Promise<string | null>;
    loadBlob(name: string): Promise<Blob | null>;
    getSize(name: string): number;
    sha1?: (str: string) => Promise<Uint8Array>;
  }
  export class EPUB {
    constructor(loader: EPUBLoader);
    init(): Promise<this>;
    destroy(): void;
  }
}
