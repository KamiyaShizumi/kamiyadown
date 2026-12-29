// SPDX-License-Identifier: AGPL-3.0-only
using System;
using System.Runtime.InteropServices;

namespace KamiyaDown.Desktop {
 [ComImport, Guid("DC1C5A9C-E88A-4DDE-A5A1-60F82A20AEF7")] class FolderDialogClass { }
 [ComImport, Guid("C0B4E2F3-BA21-4773-8DBA-335EC946EB8B")] class SaveDialogClass { }
 [ComImport, Guid("43826D1E-E718-42EE-BC55-A1E261C37BFE"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
 interface IShellItem {
  void BindToHandler(IntPtr context, ref Guid handler, ref Guid iid, out IntPtr result);
  void GetParent(out IShellItem parent);
  void GetDisplayName(uint kind, out IntPtr name);
  void GetAttributes(uint mask, out uint attributes);
  void Compare(IShellItem other, uint hint, out int order);
 }
 [ComImport, Guid("42F85136-DB7E-439C-85F1-E4075D135FC8"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
 interface IFileDialog {
  [PreserveSig] int Show(IntPtr owner);
  void SetFileTypes(uint count, IntPtr types);
  void SetFileTypeIndex(uint index); void GetFileTypeIndex(out uint index);
  void Advise(IntPtr events, out uint cookie); void Unadvise(uint cookie);
  void SetOptions(uint options); void GetOptions(out uint options);
  void SetDefaultFolder(IShellItem folder); void SetFolder(IShellItem folder); void GetFolder(out IShellItem folder);
  void GetCurrentSelection(out IShellItem item);
  void SetFileName([MarshalAs(UnmanagedType.LPWStr)] string name);
  void GetFileName([MarshalAs(UnmanagedType.LPWStr)] out string name);
  void SetTitle([MarshalAs(UnmanagedType.LPWStr)] string title);
  void SetOkButtonLabel([MarshalAs(UnmanagedType.LPWStr)] string label);
  void SetFileNameLabel([MarshalAs(UnmanagedType.LPWStr)] string label);
  void GetResult(out IShellItem item); void AddPlace(IShellItem folder, int order);
  void SetDefaultExtension([MarshalAs(UnmanagedType.LPWStr)] string extension);
  void Close(int result); void SetClientGuid(ref Guid guid); void ClearClientData(); void SetFilter(IntPtr filter);
 }
 public sealed class NativeDialog : IDisposable {
  // Single filesystem folder, existing parent, no current-directory/recent-list changes.
  public const uint FolderFlags = 0x02000868;
  IFileDialog dialog;
  public NativeDialog(bool folder, string filename = null) {
   dialog = (IFileDialog)(folder ? (object)new FolderDialogClass() : new SaveDialogClass());
   dialog.SetOptions(folder ? FolderFlags : 0x0200084A);
   dialog.SetTitle(folder ? "选择下载文件夹" : "保存文件"); dialog.SetOkButtonLabel(folder ? "选择" : "保存");
   if (!folder) dialog.SetFileName(Policy.Filename(filename));
  }
  public string Show(IntPtr owner) {
   int result = dialog.Show(owner);
   if (result == unchecked((int)0x800704C7)) return null;
   Marshal.ThrowExceptionForHR(result);
   IShellItem item; dialog.GetResult(out item); IntPtr name = IntPtr.Zero;
   try { item.GetDisplayName(0x80058000, out name); return Marshal.PtrToStringUni(name); }
   finally { if (name != IntPtr.Zero) Marshal.FreeCoTaskMem(name); Marshal.FinalReleaseComObject(item); }
  }
  public void Cancel() { try { if (dialog != null) dialog.Close(unchecked((int)0x800704C7)); } catch (COMException) { } }
  public void Dispose() { if (dialog != null) { Marshal.FinalReleaseComObject(dialog); dialog = null; } }
 }
}
