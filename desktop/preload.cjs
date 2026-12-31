// What the page may ask of the shell: the OS's own dialogs, for a path the server opens, writes, or keeps, named
// by what it is for, and its attention to the writes AI clients ask for. A sandboxed preload script is CommonJS.
const { contextBridge, ipcRenderer } = require("electron");

contextBridge.exposeInMainWorld("dbselectDesktop", {
  pickFile: (kind) => ipcRenderer.invoke("pick-file", kind),
  pickSaveFile: (kind, defaultName, extension) =>
    ipcRenderer.invoke("pick-save-file", kind, defaultName, extension),
  pickFolder: () => ipcRenderer.invoke("pick-folder"),
  aiWritesWait: (count, id, connection) =>
    void ipcRenderer.invoke("ai-writes-wait", count, id, connection),
  onReviewAiWrites: (review) => {
    const listener = (_event, id) => review(id);
    ipcRenderer.on("review-ai-writes", listener);
    return () => ipcRenderer.off("review-ai-writes", listener);
  },
});
