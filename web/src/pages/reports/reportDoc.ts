import type { PageSnapshot, ResolvedBlock } from './types';

/**
 * The report document model (docs/设计/报告体系重设计.md §4.1): a pure projection of a page
 * snapshot into a standard report — cover, executive summary, numbered sections with numbered
 * figures and tables, appendices. The dashboard keeps rendering the snapshot; the A4 document,
 * the 16:9 deck, Word and offline HTML all render a ReportDoc.
 */

export interface ReportDoc {
  cover: ReportCover;
  summary: ReportSummary;
  sections: ReportSection[];
  appendices: ReportAppendix[];
  meta: ReportMeta;
}

export interface ReportCover {
  kind: string; // report type label, e.g. 事件报告 / 健康日报
  title: string; // the conclusion, compressed (≤ 30 chars)
  object: string; // what the report is about
  period?: { start: string; end: string };
  reportNo: string;
  version: string;
  generatedAt: string; // with timezone
  generatedBy: string;
  confirmedBy?: string;
  confirmedAt?: string;
  status: string; // translated, never a raw enum
  classification: string;
}

export interface ReportSummary {
  conclusion: string; // one sentence, ≤ 60 chars (zh)
  points: ReportPoint[]; // 2–3, each "assertion + number + (figure/table/evidence ref)"
  impact: string; // "scope · degree · duration"; unknown parts written as "—（…）"
  recommendations: { text: string; risk: 'read_only' | 'approval' | 'ticket'; owner?: string; due?: string }[];
  kpis: ReportKpi[]; // 3–4, each with a comparison
}

export interface ReportPoint {
  text: string;
  ref?: string; // "图 2" / "表 1" / "E5"
}

export interface ReportKpi {
  label: string;
  value: string; // formatted with unit
  compare: string; // "阈值 2 s" / "较上期 −3" — required
  tone: 'ok' | 'warn' | 'bad' | 'neutral';
}

export interface ReportSection {
  number: string; // "1", "1.1"
  title: string; // an assertion, not a noun
  lead: string[]; // ≤ 3 sentences
  figures: ReportFigure[];
  tables: ReportTable[];
  blocks: ResolvedBlock[]; // other blocks rendered as is (text, lists, evidence rows)
}

export interface ReportFigure {
  number: number; // 图 N, numbered across the document
  caption: string; // assertive takeaway
  subcaption?: string; // object · metric · window
  source: string; // "来源：Prometheus · 查询见附录 A-3"
  block: ResolvedBlock; // the chart block to render
}

export interface ReportTable {
  number: number; // 表 N
  caption: string;
  source?: string;
  block: ResolvedBlock;
}

export interface ReportAppendix {
  letter: 'A' | 'B' | 'C' | 'D';
  title: string; // A 数据来源与口径 · B 证据清单 · C 局限与未确认项 · D 调查过程/修订记录
  items: { id: string; title: string; body: string; query?: string; window?: string }[]; // id: "A-1"
}

export interface ReportMeta {
  header: string;
  footer: string;
  figures: { number: number; caption: string }[];
  tables: { number: number; caption: string }[];
}

/** Section mapping of one template: which block goes to which numbered section, and the section's title pattern. */
export interface SectionSpec {
  number: string;
  titleKey: string; // i18n key of the fallback (noun) title; an assertive title from takeaways wins
  blockKeys: string[];
}

/** Section mappings per template key (§4.1, §5). Front-end constants until PR-E moves them into templates. */
export const TEMPLATE_SECTIONS: Record<string, SectionSpec[]> = {
  // TODO(agy): one entry per preset template, ordered by the reader's questions (what happened →
  // how bad → why → what was ruled out → what to do), per §4.3 and §5.
};

/** Builds the document from a snapshot. Pure; language picks labels; timezone formats times. */
export function buildReportDoc(snapshot: PageSnapshot, templateKey: string, language: string, timezone: string): ReportDoc {
  void snapshot;
  void templateKey;
  void language;
  void timezone;
  throw new Error('TODO(agy)');
}
