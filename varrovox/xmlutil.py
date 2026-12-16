"""Shared XML/XHTML namespaces, hardened lxml parsers, and OPF/TOC/nav helpers (zero BS4/book deps)."""
from __future__ import annotations

import posixpath
import re
import urllib.parse
import zipfile
from dataclasses import dataclass, field
from pathlib import Path
from typing import Sequence

from lxml import etree, html as lxml_html

XHTML_NS = "http://www.w3.org/1999/xhtml"
EPUB_NS = "http://www.idpf.org/2007/ops"
OPF_NS = "http://www.idpf.org/2007/opf"
DC_NS = "http://purl.org/dc/elements/1.1/"
NCX_NS = "http://www.daisy.org/z3986/2005/ncx/"
SMIL_NS = "http://www.w3.org/ns/SMIL"
CONTAINER_NS = "urn:oasis:names:tc:opendocument:xmlns:container"

EPUB_NSMAP = {
    "c": CONTAINER_NS,
    "opf": OPF_NS,
    "dc": DC_NS,
    "ncx": NCX_NS,
}

NAV_FILENAME = "varrovox-nav.xhtml"

MAX_ZIP_ENTRY_BYTES = 64 * 1024 * 1024    # 64 MiB single EPUB member cap
MAX_ZIP_TOTAL_BYTES = 256 * 1024 * 1024   # 256 MiB cumulative uncompressed read cap

_XML_CTRL_RE = re.compile(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]")


MAX_ZIP_ENTRIES = 10_000


def safe_zip_read(
    zf: zipfile.ZipFile,
    name: str | zipfile.ZipInfo,
    *,
    max_bytes: int = MAX_ZIP_ENTRY_BYTES,
    budget: list[int] | None = None,
) -> bytes:
    """Read a ZIP member with per-entry and optional cumulative uncompressed byte limits."""
    info = name if isinstance(name, zipfile.ZipInfo) else zf.getinfo(name)
    label = info.filename
    if info.file_size > max_bytes:
        raise ValueError(f"EPUB entry {label!r} exceeds size limit ({info.file_size} > {max_bytes} bytes)")
    effective_cap = max_bytes
    if budget is not None:
        if budget[0] <= 0:
            raise ValueError("EPUB uncompressed content exceeds total size limit")
        effective_cap = min(effective_cap, budget[0])
    chunks: list[bytes] = []
    total = 0
    with zf.open(info, "r") as fp:
        while True:
            chunk = fp.read(65536)
            if not chunk:
                break
            total += len(chunk)
            if total > effective_cap:
                raise ValueError(f"EPUB entry {label!r} exceeds uncompressed size limit ({effective_cap} bytes)")
            chunks.append(chunk)
    if budget is not None:
        budget[0] -= total
    return b"".join(chunks)


@dataclass
class TocNode:
    title: str
    href: str
    fragment: str = ""
    children: list["TocNode"] = field(default_factory=list)


def safe_xml_parser(*, recover: bool = False, remove_comments: bool = True, remove_pis: bool = True) -> etree.XMLParser:
    """Hardened lxml XML parser blocking external entities, network fetches, PIs, and XML bombs."""
    return etree.XMLParser(
        recover=recover,
        resolve_entities=False,
        no_network=True,
        huge_tree=False,
        remove_comments=remove_comments,
        remove_pis=remove_pis,
    )


def localname(el_or_tag) -> str:
    tag = el_or_tag.tag if hasattr(el_or_tag, "tag") else el_or_tag
    if not isinstance(tag, str):
        return ""
    return tag.rsplit("}", 1)[-1].lower()


def rel_href(from_file: str, to_file: str) -> str:
    rel = posixpath.relpath(to_file, posixpath.dirname(from_file) or ".")
    return "/".join(urllib.parse.quote(part, safe="@:+$,;-_.!~*'()") for part in rel.split("/"))


def inside_container(href: str) -> bool:
    """True if a normalized manifest href stays inside the EPUB container root. hrefs are
    reused as on-disk paths under xhtml/, so '/abs', '../up', or '\\' must never get through."""
    return (
        bool(href)
        and href not in (".", "..")
        and not href.startswith(("/", "../"))
        and "\x00" not in href
        and "\\" not in href
    )


def clean_xml_text(s: str) -> str:
    return _XML_CTRL_RE.sub("", s or "")


def clean_title(raw: str, fallback: str = "Untitled") -> str:
    s = " ".join(clean_xml_text(raw).split()).strip()
    return s or fallback


def title_from_filename(path: Path) -> str:
    stem = re.sub(r"[_]+", " ", path.stem)
    stem = re.sub(r"\s+", " ", stem).strip(" -_")
    return stem or "Untitled"


def strip_html_text(raw: str) -> str:
    """Strip HTML tags/entities to normalized plain text using lxml (without BeautifulSoup)."""
    if not raw:
        return ""
    if "<" not in raw and "&" not in raw:
        return " ".join(raw.split())
    try:
        frag = lxml_html.fromstring(f"<div>{raw}</div>")
        return " ".join(t.strip() for t in frag.itertext() if t.strip())
    except (etree.ParserError, ValueError):
        return " ".join(raw.split())


def parse_opf_manifest_and_spine(opf: etree._Element, base: str) -> tuple[dict[str, dict], list[str], list[str]]:
    manifest: dict[str, dict] = {}
    for item in opf.iterfind(".//opf:manifest/opf:item", namespaces=EPUB_NSMAP):
        raw_href = item.get("href", "")
        unquoted = urllib.parse.unquote(raw_href)
        href = posixpath.normpath(posixpath.join(base, unquoted))
        if not inside_container(href):
            continue  # untrusted input: drop items that point outside the container
        iid = item.get("id")
        if iid:
            manifest[iid] = {
                "id": iid,
                "href": href,
                "type": item.get("media-type", ""),
                "props": item.get("properties", ""),
            }
    spine_ids = [
        i.get("idref")
        for i in opf.iterfind(".//opf:spine/opf:itemref", namespaces=EPUB_NSMAP)
        if i.get("idref") in manifest
    ]
    spine = [manifest[idref]["href"] for idref in spine_ids]
    return manifest, spine_ids, spine


def read_epub_package(
    zf: zipfile.ZipFile,
    *,
    budget: list[int] | None = None,
) -> tuple[str, str, etree._Element, str, dict[str, dict], list[str], list[str]]:
    """Parse `META-INF/container.xml` and the OPF package using a hardened XML parser."""
    infos = zf.infolist()
    if len(infos) > MAX_ZIP_ENTRIES:
        raise ValueError(f"EPUB exceeds maximum entry count ({len(infos)} > {MAX_ZIP_ENTRIES})")
    parser = safe_xml_parser()
    container = etree.fromstring(
        safe_zip_read(zf, "META-INF/container.xml", max_bytes=1024 * 1024, budget=budget),
        parser=parser,
    )
    rootfile = container.find(".//c:rootfile", namespaces=EPUB_NSMAP)
    if rootfile is None or not rootfile.get("full-path"):
        raise ValueError("EPUB container.xml missing rootfile full-path")
    raw_opf_path = (rootfile.get("full-path") or "").strip()
    if not raw_opf_path or "\\" in raw_opf_path or "\x00" in raw_opf_path or raw_opf_path.startswith("/"):
        raise ValueError(f"EPUB container.xml has invalid rootfile full-path: {raw_opf_path!r}")
    opf_path = posixpath.normpath(raw_opf_path)
    if not inside_container(opf_path):
        raise ValueError(f"EPUB container.xml rootfile escapes container: {raw_opf_path!r}")
    base = posixpath.dirname(opf_path)
    opf = etree.fromstring(
        safe_zip_read(zf, opf_path, max_bytes=16 * 1024 * 1024, budget=budget),
        parser=parser,
    )
    version = opf.get("version", "2.0")
    manifest, spine_ids, spine = parse_opf_manifest_and_spine(opf, base)
    return opf_path, base, opf, version, manifest, spine_ids, spine


def _is_safe_internal_href(href: str) -> bool:
    if not inside_container(href):
        return False
    first_sep = href.find("/")
    prefix = href if first_sep < 0 else href[:first_sep]
    return ":" not in prefix


def _href_and_frag(base: str, raw_href: str) -> tuple[str, str]:
    path_part, _, frag_part = (raw_href or "").strip().partition("#")
    if not path_part:
        return "", urllib.parse.unquote(frag_part)
    unquoted = urllib.parse.unquote(path_part)
    first_sep = unquoted.find("/")
    prefix = unquoted if first_sep < 0 else unquoted[:first_sep]
    if ":" in prefix or "\\" in unquoted or "\x00" in unquoted or unquoted.startswith("/"):
        return "", ""
    href = posixpath.normpath(posixpath.join(base, unquoted))
    if not _is_safe_internal_href(href):
        return "", ""
    return href, urllib.parse.unquote(frag_part)


def _parse_nav_ol_lxml(ol: etree._Element, base: str) -> list[TocNode]:
    out: list[TocNode] = []
    for li in ol:
        if localname(li) != "li":
            continue
        title, href, frag = "", "", ""
        label_el = next((c for c in li if localname(c) == "a"), None)
        if label_el is None:
            label_el = next((c for c in li if localname(c) == "span"), None)
        if label_el is not None:
            title = " ".join("".join(label_el.itertext()).split())
            if localname(label_el) == "a" and label_el.get("href"):
                href, frag = _href_and_frag(base, label_el.get("href"))
        child_ol = next((c for c in li if localname(c) == "ol"), None)
        children = _parse_nav_ol_lxml(child_ol, base) if child_ol is not None else []
        if href or children:
            out.append(TocNode(title=title, href=href, fragment=frag, children=children))
    return out


def parse_ncx_points(points: list[etree._Element], base: str) -> list[TocNode]:
    out: list[TocNode] = []
    for p in points:
        label = p.find("ncx:navLabel/ncx:text", namespaces=EPUB_NSMAP)
        content = p.find("ncx:content", namespaces=EPUB_NSMAP)
        title = " ".join("".join(label.itertext()).split()) if label is not None else ""
        href, frag = "", ""
        if content is not None and content.get("src"):
            href, frag = _href_and_frag(base, content.get("src"))
        child_pts = p.findall("ncx:navPoint", namespaces=EPUB_NSMAP)
        children = parse_ncx_points(child_pts, base) if child_pts else []
        if href or children:
            out.append(TocNode(title=title, href=href, fragment=frag, children=children))
    return out


def parse_epub_toc_tree(
    zf: zipfile.ZipFile,
    manifest: dict[str, dict],
    *,
    budget: list[int] | None = None,
) -> list[TocNode]:
    """Parse hierarchical TOC tree (preserving `#fragment`) from EPUB3 nav or EPUB2 NCX."""
    names = set(zf.namelist())
    for item in manifest.values():
        if "nav" in item["props"].split() and item["href"] in names:
            root = etree.fromstring(
                safe_zip_read(zf, item["href"], max_bytes=16 * 1024 * 1024, budget=budget),
                parser=safe_xml_parser(recover=True),
            )
            if root is None:
                continue
            navs = [el for el in root.iter() if localname(el) == "nav"]
            toc_nav = next(
                (n for n in navs if n.get(f"{{{EPUB_NS}}}type") == "toc" or n.get("epub:type") == "toc"),
                navs[0] if navs else None,
            )
            if toc_nav is not None:
                ol = next((el for el in toc_nav.iter() if localname(el) == "ol"), None)
                if ol is not None:
                    return _parse_nav_ol_lxml(ol, posixpath.dirname(item["href"]))
    for item in manifest.values():
        if item["type"] == "application/x-dtbncx+xml" and item["href"] in names:
            ncx = etree.fromstring(
                safe_zip_read(zf, item["href"], max_bytes=16 * 1024 * 1024, budget=budget),
                parser=safe_xml_parser(),
            )
            nav_map = ncx.find("ncx:navMap", namespaces=EPUB_NSMAP)
            if nav_map is not None:
                return parse_ncx_points(list(nav_map.findall("ncx:navPoint", namespaces=EPUB_NSMAP)), posixpath.dirname(item["href"]))
    raise ValueError("EPUB has no table of contents")


def parse_opf_metadata_bytes(opf_bytes: bytes) -> dict:
    meta: dict = {
        "title": "",
        "author": "",
        "language": "en",
        "description": "",
        "year": 0,
        "genre": "",
        "identifiers": [],
        "cover_href": "",
    }
    if not opf_bytes:
        return meta
    try:
        root = etree.fromstring(opf_bytes, parser=safe_xml_parser())
    except etree.XMLSyntaxError:
        return meta

    def dc(name: str) -> str:
        el = root.find(f".//dc:{name}", namespaces=EPUB_NSMAP)
        return (el.text or "").strip() if el is not None else ""

    meta["title"] = dc("title")
    meta["author"] = dc("creator")
    meta["language"] = dc("language") or "en"
    meta["description"] = strip_html_text(dc("description"))
    meta["genre"] = dc("subject")
    m_yr = re.search(r"\b((?:1[0-9]|20)\d{2})\b", dc("date"))
    if m_yr:
        meta["year"] = int(m_yr.group(1))
    for el in root.iterfind(".//dc:identifier", namespaces=EPUB_NSMAP):
        val = (el.text or "").strip()
        if val and val not in meta["identifiers"]:
            meta["identifiers"].append(val)

    manifest_by_id: dict[str, str] = {}
    for item in root.iterfind(".//opf:manifest/opf:item", namespaces=EPUB_NSMAP):
        iid = item.get("id") or ""
        href = item.get("href") or ""
        if iid and href:
            manifest_by_id[iid] = href
        if "cover-image" in (item.get("properties") or "").split() and href:
            meta["cover_href"] = href
    if not meta["cover_href"]:
        for m in root.iter():
            if localname(m) == "meta" and (m.get("name") or "").lower() == "cover":
                cid = m.get("content") or ""
                if cid in manifest_by_id:
                    meta["cover_href"] = manifest_by_id[cid]
                    break
    return meta


def build_nav_xhtml(
    title: str,
    nodes: Sequence[TocNode],
    *,
    lang: str = "en",
    nav_zip_path: str | None = None,
) -> bytes:
    """Build a valid EPUB3 `nav.xhtml` document from `TocNode` entries (flat or nested)."""
    root = etree.Element(
        f"{{{XHTML_NS}}}html",
        nsmap={None: XHTML_NS, "epub": EPUB_NS},
    )
    if lang:
        root.set("{http://www.w3.org/XML/1998/namespace}lang", lang)
    head = etree.SubElement(root, f"{{{XHTML_NS}}}head")
    t_el = etree.SubElement(head, f"{{{XHTML_NS}}}title")
    t_el.text = clean_xml_text(title) or "Table of Contents"
    body = etree.SubElement(root, f"{{{XHTML_NS}}}body")
    nav = etree.SubElement(body, f"{{{XHTML_NS}}}nav")
    nav.set(f"{{{EPUB_NS}}}type", "toc")
    nav.set("id", "toc")
    h1 = etree.SubElement(nav, f"{{{XHTML_NS}}}h1")
    h1.text = "Table of Contents"
    top_ol = etree.SubElement(nav, f"{{{XHTML_NS}}}ol")

    def add_nodes(parent_ol: etree._Element, items: Sequence[TocNode]):
        for node in items:
            if not node.href and not node.children:
                continue
            li = etree.SubElement(parent_ol, f"{{{XHTML_NS}}}li")
            label = clean_xml_text(node.title) or "Section"
            if node.href and _is_safe_internal_href(node.href):
                href = rel_href(nav_zip_path, node.href) if nav_zip_path else node.href
                if node.fragment:
                    href = f"{href}#{node.fragment}"
                a = etree.SubElement(li, f"{{{XHTML_NS}}}a", href=href)
                a.text = label
            else:
                span = etree.SubElement(li, f"{{{XHTML_NS}}}span")
                span.text = label
            if node.children:
                sub_ol = etree.SubElement(li, f"{{{XHTML_NS}}}ol")
                add_nodes(sub_ol, node.children)
                if len(sub_ol) == 0:
                    li.remove(sub_ol)

    add_nodes(top_ol, nodes)
    body_bytes = etree.tostring(root, encoding="utf-8", pretty_print=True, xml_declaration=False, method="xml")
    return b'<?xml version="1.0" encoding="utf-8"?>\n<!DOCTYPE html>\n' + body_bytes
