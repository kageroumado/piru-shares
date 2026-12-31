// The page's own words, in English and Simplified Chinese. The session's text is shown as it
// comes; nothing here is ever built from it.

const en = {
  pageTitle: "Shared Piru Session",
  sharedSession: "Shared Session",
  modelEstimate: "Model estimate · not medical advice",
  opening: "Opening…",

  toLightLabel: "Switch to light mode",
  toDarkLabel: "Switch to dark mode",

  relativeTimes: "T+ counts from the first dose",
  started: "Started {date}, {time}",
  inProgress: "In progress",
  live: "Live",
  refresh: "Refresh",
  refreshUpToDate: "Up to date",
  refreshUpdated: "Updated",
  refreshFailed: "Couldn't refresh",

  layout: "Timeline layout",
  layoutCombined: "Combined",
  layoutBySubstance: "By substance",
  slider: "Time in session",
  now: "Now",
  sessionPeak: "Session peak",
  substance: "Substance",
  intensity: "Intensity",
  phase: "Phase",
  inBody: "In body",
  amountInBody: "{amount} in body",
  noEffect: "no modeled effect",
  andMore: "and {count} more",

  phaseOnset: "Onset",
  phaseComeup: "Come-up",
  phasePeak: "Peak",
  phaseOffset: "Offset",
  phaseAfterglow: "Afterglow",
  phaseEnded: "Ended",
  phaseBefore: "Not yet",

  classInteractions: "Class Interactions",
  severityCaution: "Caution",
  severityUnsafe: "Unsafe",
  severityDangerous: "Dangerous",

  pkFindings: "Pharmacokinetic Findings",
  pkWith: "With",
  pkMechanism: "Mechanism",
  pkEffect: "Effect",
  pkSource: "Source",

  elimination: "Elimination",
  halfLife: "Half-life",
  zeroOrder: "Zero-order",
  peakAmount: "Peak amount",
  gone50: "50% gone",
  gone90: "90% gone",
  cleared: "Cleared",

  entries: "Doses and Notes",
  unknownAmount: "Unknown amount",
  notModeled: "Not modeled",
  timingOnly: "Curve shows timing only",
  intensityTimingOnly: "Timing only",
  dailyMedication: "Daily medication",
  over: "over {duration}",
  checkIn: "Check-in",
  summary: "Summary",
  shulgin: "Shulgin {rating}",
  mood: "Mood {value}",
  energy: "Energy {value}",
  social: "Social {value}",
  workedLess: "Worked less than usual",
  workedSame: "Worked about right",
  workedMore: "Worked more than usual",
  heartRate: "{value} bpm",
  showOnTimeline: "Show {time} on the timeline",

  copyMarkdown: "Copy as Markdown",
  copyTripReport: "Copy as Trip Report",
  copied: "Copied",
  copyFailed: "Couldn't copy",

  decrypted: "Decrypted in your browser. The server holds only encrypted data.",
  offlineLink: "This session is carried in the link itself. Nothing was requested from a server.",
  sharedFrom: "Shared from Piru",
  getPiru: "Get Piru",

  errorNotFound: "This link has expired or was deleted.",
  errorIncomplete: "This link is incomplete. Copy the whole link, including everything after the #.",
  errorUnreadable: "This link can't be opened. Its key is wrong or its data is damaged.",
  errorNewer: "This session was made by a newer Piru than this page can read.",
  errorTooLarge: "This session is too large to open.",
  errorOffline: "Couldn't reach the server. Check your connection and try again.",
  errorBusy: "The server is busy. Try again in a minute.",
  errorUnsupported: "This browser can't open Piru links. Use a current Safari, Chrome or Firefox.",
  tryAgain: "Try Again",
};

const zhHans = {
  pageTitle: "共享的 Piru 场次",
  sharedSession: "共享场次",
  modelEstimate: "模型估算 · 不构成医疗建议",
  opening: "正在打开…",

  toLightLabel: "切换到浅色模式",
  toDarkLabel: "切换到深色模式",

  relativeTimes: "T+ 从首次用药起算",
  started: "开始于 {date} {time}",
  inProgress: "进行中",
  live: "实时",
  refresh: "刷新",
  refreshUpToDate: "已是最新",
  refreshUpdated: "已更新",
  refreshFailed: "刷新失败",

  layout: "时间轴布局",
  layoutCombined: "合并",
  layoutBySubstance: "按物质",
  slider: "场次内时间",
  now: "现在",
  sessionPeak: "本场峰值",
  substance: "物质",
  intensity: "强度",
  phase: "阶段",
  inBody: "体内",
  amountInBody: "体内 {amount}",
  noEffect: "无建模效应",
  andMore: "以及另外 {count} 种",

  phaseOnset: "起效",
  phaseComeup: "上升期",
  phasePeak: "高峰期",
  phaseOffset: "消退期",
  phaseAfterglow: "余韵",
  phaseEnded: "已结束",
  phaseBefore: "尚未开始",

  classInteractions: "类别相互作用",
  severityCaution: "谨慎",
  severityUnsafe: "不安全",
  severityDangerous: "危险",

  pkFindings: "药代动力学发现",
  pkWith: "合用",
  pkMechanism: "作用机制",
  pkEffect: "影响",
  pkSource: "来源",

  elimination: "消除",
  halfLife: "半衰期",
  zeroOrder: "零级消除",
  peakAmount: "峰值量",
  gone50: "消除 50%",
  gone90: "消除 90%",
  cleared: "清除完毕",

  entries: "剂量与备注",
  unknownAmount: "用量未知",
  notModeled: "未建模",
  timingOnly: "曲线仅表示时间",
  intensityTimingOnly: "仅表示时间",
  dailyMedication: "每日用药",
  over: "历时 {duration}",
  checkIn: "状态确认",
  summary: "摘要",
  shulgin: "Shulgin {rating}",
  mood: "心情 {value}",
  energy: "精力 {value}",
  social: "社交 {value}",
  workedLess: "效果比平时弱",
  workedSame: "效果和平时差不多",
  workedMore: "效果比平时强",
  heartRate: "{value} bpm",
  showOnTimeline: "在时间轴上显示 {time}",

  copyMarkdown: "复制为 Markdown",
  copyTripReport: "复制为体验报告",
  copied: "已复制",
  copyFailed: "复制失败",

  decrypted: "在你的浏览器中解密。服务器仅保存加密数据。",
  offlineLink: "此场次完全包含在链接中，没有向服务器请求任何数据。",
  sharedFrom: "分享自 Piru",
  getPiru: "获取 Piru",

  errorNotFound: "此链接已过期或已被删除。",
  errorIncomplete: "此链接不完整。复制完整链接，包括 # 之后的全部内容。",
  errorUnreadable: "无法打开此链接。密钥有误或数据已损坏。",
  errorNewer: "此场次由更新版本的 Piru 创建，此页面无法读取。",
  errorTooLarge: "此场次过大，无法打开。",
  errorOffline: "无法连接服务器。检查网络连接后重试。",
  errorBusy: "服务器繁忙，一分钟后重试。",
  errorUnsupported: "此浏览器无法打开 Piru 链接。使用新版 Safari、Chrome 或 Firefox。",
  tryAgain: "重试",
};

export const STRINGS = Object.freeze({ en: Object.freeze(en), "zh-Hans": Object.freeze(zhHans) });

/** `en` or `zh-Hans`: the first of the browser's languages the page has words for. */
export function pickLanguage(languages) {
  for (const tag of Array.isArray(languages) ? languages : []) {
    if (typeof tag !== "string") continue;
    const primary = tag.toLowerCase().split("-")[0];
    if (primary === "zh") return "zh-Hans";
    if (primary === "en") return "en";
  }
  return "en";
}

/** The words of one language. `t(key, values)` fills `{name}` places; values are shown as text. */
export function translator(language) {
  const table = STRINGS[language] ?? STRINGS.en;
  const t = (key, values) => {
    const template = table[key] ?? STRINGS.en[key] ?? key;
    if (!values) return template;
    return template.replace(/\{(\w+)\}/g, (whole, name) => (Object.hasOwn(values, name) ? String(values[name]) : whole));
  };
  t.language = STRINGS[language] ? language : "en";
  return t;
}
