export async function downloadWorkspaceFile(name: string, body: Uint8Array<ArrayBuffer>, media: string) {
  const link = document.createElement("a");
  const uri = URL.createObjectURL(new Blob([body], { type: media }));
  link.href = uri;
  link.download = name;
  document.body.appendChild(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(uri), 5000);
}
