// What the page may ask of the shell: the OS's own dialogs, for a path the server opens, writes, or keeps, named
// by what it is for, its attention to the writes AI clients ask for, and the path of a file the page was given. A
// sandboxed preload script is CommonJS.
const { contextBridge, ipcRenderer, webUtils } = require("electron");

contextBridge.exposeInMainWorld("dbselectDesktop", {
  pickFile: (kind) => ipcRenderer.invoke("pick-file", kind),
  pickSaveFile: (kind, defaultName, extension) =>
    ipcRenderer.invoke("pick-save-file", kind, defaultName, extension),
  pickDataFiles: () => ipcRenderer.invoke("pick-data-files"),
  pathOf: (file) => webUtils.getPathForFile(file),
  onOpenFiles: (open) => {
    ipcRenderer.on("open-files", (_event, paths) => open(paths));
    ipcRenderer.send("takes-files");
  },
  pickFolder: () => ipcRenderer.invoke("pick-folder"),
  pathOf: (file) => webUtils.getPathForFile(file),
  aiWritesWait: (count, id, connection) =>
    void ipcRenderer.invoke("ai-writes-wait", count, id, connection),
  onReviewAiWrites: (review) => {
    const listener = (_event, id) => review(id);
    ipcRenderer.on("review-ai-writes", listener);
    return () => ipcRenderer.off("review-ai-writes", listener);
  },
});
