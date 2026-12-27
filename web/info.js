(() => {
  "use strict";

  const termsKey = "transfer.terms.v2";
  const languageKey = "transfer.info.language";
  const copy = {
    vi: {
      about: "Giới thiệu", disclaimer: "Miễn trừ trách nhiệm",
      agree: "Đồng ý", close: "Đóng",
      intro: "TRANSFER.EXE là dự án homelab cá nhân, phi thương mại. Bạn có thể gửi tệp mà không cần tài khoản.",
      encryption: "Trình duyệt mã hóa đầu cuối (E2EE) trước khi gửi tệp. Máy chủ không có khóa để đọc nội dung.",
      expiry: "Người gửi chọn hạn 1, 3 hoặc 7 ngày. Khi hết hạn, liên kết ngừng hoạt động và hệ thống tự dọn tệp theo lịch.",
      access: "Ai có liên kết đầy đủ hoặc mã QR còn hiệu lực đều có thể tải tệp. Chỉ chia sẻ với người bạn tin tưởng.",
      rules: "Bạn chịu trách nhiệm về nội dung mình chia sẻ. Không gửi mã độc, nội dung trái pháp luật hoặc vi phạm bản quyền.",
      limits: "Trong phạm vi pháp luật cho phép, người vận hành không chịu trách nhiệm về thiệt hại do lộ liên kết, mã QR hoặc sử dụng dịch vụ sai mục đích.",
      backup: "Dịch vụ có thể gián đoạn và tệp có thể bị mất. Hãy giữ bản sao các tệp quan trọng.",
      service: "Người vận hành có thể đặt MAX_STORAGE_BYTES để giới hạn tổng dung lượng lưu trữ; nếu không đặt, giới hạn này không được áp dụng. Khi không đủ dung lượng, tải lên có thể bị từ chối với HTTP 507. Hệ thống không xóa các liên kết còn hiệu lực để giải phóng chỗ. Biện pháp hạn chế lạm dụng bổ sung vẫn đang được xem xét; hiện không có cam kết tự động phát hiện bot.",
      prompt: "Nếu không đồng ý, hãy đóng trang này."
    },
    en: {
      about: "About", disclaimer: "Disclaimer",
      agree: "I agree", close: "Close",
      intro: "TRANSFER.EXE is a personal, non-commercial homelab project. You can send files without an account.",
      encryption: "Your browser uses end-to-end encryption (E2EE) before uploading. The server has no key to read your file.",
      expiry: "The sender chooses 1, 3 or 7 days. When the link expires, access stops and the system removes the file during scheduled cleanup.",
      access: "Anyone with a valid full link or QR code can download the file. Share it only with people you trust.",
      rules: "You are responsible for what you share. Do not send malware, illegal content or material that infringes copyright.",
      limits: "To the extent permitted by law, the operator accepts no liability for harm caused by a leaked link or QR code, or by misuse of the service.",
      backup: "Service may be interrupted and files may be lost. Keep a backup of important files.",
      service: "The operator may set MAX_STORAGE_BYTES to limit total stored data; if unset, this limit is not applied. Uploads may be rejected with HTTP 507 when capacity is insufficient. The service does not evict valid links to make room. Additional abuse controls are deferred; no automatic bot detection is provided.",
      prompt: "If you disagree, close this page."
    }
  };

  function read(key) {
    try { return localStorage.getItem(key); } catch { return null; }
  }
  function save(key, value) {
    try { localStorage.setItem(key, value); } catch { /* Current page only. */ }
  }

  const saved = read(languageKey);
  let language = saved === "vi" || saved === "en" ? saved :
    (navigator.language.toLowerCase().startsWith("vi") ? "vi" : "en");
  let mode;
  const footer = document.querySelector(".site-foot");
  const dialog = document.createElement("dialog");
  dialog.id = "infoDialog";
  dialog.className = "confirm-dialog info-dialog";
  dialog.setAttribute("aria-labelledby", "infoTitle");
  dialog.innerHTML = `
    <div class="info-head">
      <h2 id="infoTitle" tabindex="-1" autofocus></h2>
      <button type="button" lang="vi" aria-label="Tiếng Việt">VI</button>
      <button type="button" lang="en" aria-label="English">EN</button>
      <button type="button" id="infoClose">×</button>
    </div>
    <div class="info-copy"></div>
    <button type="button" id="infoAgree"></button>`;
  document.body.append(dialog);
  const title = dialog.querySelector("h2");
  const close = dialog.querySelector("#infoClose");
  const agree = dialog.querySelector("#infoAgree");
  const body = dialog.querySelector(".info-copy");
  const languages = dialog.querySelectorAll("button[lang]");

  function render() {
    const text = copy[language];
    const first = mode === "first";
    dialog.lang = language;
    title.textContent = text[first ? "disclaimer" : mode];
    close.hidden = first;
    close.setAttribute("aria-label", text.close);
    agree.hidden = !first;
    agree.textContent = text.agree;
    for (const button of languages) {
      button.setAttribute("aria-pressed", String(language === button.lang));
    }
    const sections = mode === "about" ? ["intro", "encryption", "expiry", "access", "service"] :
      ["access", "rules", "limits", "backup"];
    if (first) sections.push("prompt");
    body.replaceChildren(...sections.map(key => {
      const p = document.createElement("p");
      p.textContent = text[key];
      return p;
    }));
    dialog.scrollTop = 0;
  }

  function show(section) {
    mode = section;
    render();
    dialog.showModal();
  }
  for (const button of languages) {
    button.onclick = () => {
      language = button.lang;
      save(languageKey, language);
      render();
    };
  }
  dialog.oncancel = event => {
    if (mode === "first") event.preventDefault();
  };
  close.onclick = () => dialog.close();
  agree.onclick = () => {
    save(termsKey, "accepted");
    dialog.close();
  };
  window.addEventListener("storage", event => {
    if (event.key === termsKey && event.newValue === "accepted" && mode === "first" && dialog.open) {
      dialog.close();
    }
  });
  for (const section of ["about", "disclaimer"]) {
    const button = document.createElement("button");
    button.type = "button";
    button.id = "info" + copy.en[section];
    button.textContent = `[ ${section.toUpperCase()} ]`;
    button.setAttribute("aria-haspopup", "dialog");
    button.onclick = () => show(section);
    footer.append(button);
  }
  if (read(termsKey) !== "accepted") show("first");
})();
