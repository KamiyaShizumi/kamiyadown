// SPDX-License-Identifier: AGPL-3.0-only
using System;
using System.Collections.Generic;
using System.Drawing;
using System.IO;
using System.Runtime.InteropServices;
using System.Threading.Tasks;
using System.Windows.Forms;
using Microsoft.Web.WebView2.Core;

namespace KamiyaDown.Desktop {
 public sealed class DesktopView : Form {
  [DllImport("user32.dll")] static extern short GetKeyState(int key);
  public CoreWebView2 Core { get; private set; }
  CoreWebView2Controller controller; readonly Panel surface = new Panel { Dock = DockStyle.Fill };
  readonly DesktopHost host; public readonly bool MainView;
  public bool Loading, PageFailed; public NativeDialog Dialog;
  public readonly NavigationState Navigation = new NavigationState();
  readonly HashSet<CoreWebView2DownloadOperation> downloads = new HashSet<CoreWebView2DownloadOperation>();
  public DesktopView(DesktopHost host, bool main) {
   this.host=host;MainView=main;Text="KamiyaDown";Size=new Size(1120,800);MinimumSize=new Size(480,560);
   StartPosition=FormStartPosition.CenterScreen;Controls.Add(surface);
   try{Icon=System.Drawing.Icon.ExtractAssociatedIcon(Application.ExecutablePath);}catch{}
   Resize += (s,e) => { if (controller!=null) controller.Bounds=surface.ClientRectangle; };
   Activated += (s,e) => { if (controller!=null) controller.MoveFocus(CoreWebView2MoveFocusReason.Programmatic); };
   FormClosed += (s,e) => { CancelDialog();foreach(var d in new List<CoreWebView2DownloadOperation>(downloads)) d.Cancel();if(controller!=null)controller.Close(); };
  }
  public async Task Initialize(CoreWebView2Environment environment, string bootstrap) {
   if (Environment.GetEnvironmentVariable("KAMIYADOWN_ACCEPTANCE")=="1") {
    var options=environment.CreateCoreWebView2ControllerOptions();options.IsInPrivateModeEnabled=true;options.ProfileName="acceptance";
    controller=await environment.CreateCoreWebView2ControllerAsync(surface.Handle,options);
   } else controller=await environment.CreateCoreWebView2ControllerAsync(surface.Handle);
   if (IsDisposed) { controller.Close();return; }
   controller.Bounds=surface.ClientRectangle;controller.IsVisible=true;Core=controller.CoreWebView2;
   controller.AcceleratorKeyPressed+=(s,e)=>{
    if(e.KeyEventKind!=CoreWebView2KeyEventKind.KeyDown&&e.KeyEventKind!=CoreWebView2KeyEventKind.SystemKeyDown)return;
    string command=Policy.Shortcut((int)e.VirtualKey,(GetKeyState(17)&0x8000)!=0,(GetKeyState(16)&0x8000)!=0,(GetKeyState(18)&0x8000)!=0);
    if(command==null)return;e.Handled=true;
    // Return from the synchronous WebView event before invoking browser APIs.
    if(!IsDisposed)BeginInvoke(new Action(()=>{
     if(IsDisposed||host.Closing||Core==null)return;
     if(Policy.Command(command)){host.ExecuteCommand(command);return;}
     switch(command){case "reload":Core.Reload();break;case "back":Back();break;case "forward":Forward();break;case "zoomIn":Zoom(.1);break;case "zoomOut":Zoom(-.1);break;case "zoomReset":Zoom(0);break;}
    }));
   };
   Core.Settings.IsWebMessageEnabled=MainView;Core.Settings.AreDevToolsEnabled=false;Core.Settings.IsStatusBarEnabled=false;
   Core.Settings.AreBrowserAcceleratorKeysEnabled=false;
   Core.Settings.IsBuiltInErrorPageEnabled=false;Core.Settings.IsGeneralAutofillEnabled=false;Core.Settings.IsPasswordAutosaveEnabled=false;
   Core.LaunchingExternalUriScheme+=(s,e)=>e.Cancel=true;
   Core.PermissionRequested += (s,e) => { e.State=CoreWebView2PermissionState.Deny;e.Handled=true; };
   Core.NavigationStarting += Navigate;
   Core.FrameNavigationStarting += (s,e) => { if(Policy.Route(e.Uri,host.Origin,MainView,false,false,false)=="block")e.Cancel=true; };
   Core.ContentLoading += (s,e) => { Navigation.Committed();PageFailed=false;if(MainView)host.DocumentCommitted(); };
   Core.NavigationCompleted += (s,e) => { Loading=false;if(!e.IsSuccess && e.WebErrorStatus!=CoreWebView2WebErrorStatus.OperationCanceled) PageError("页面暂时无法打开，请重新加载后重试。");else if(e.HttpStatusCode>=400)PageError("页面或文件暂时不可用，请返回检查后重试。"); };
   Core.ProcessFailed += (s,e) => { Navigation.Committed();PageError("页面进程已退出，请重新加载后重试。"); };
   Core.WindowCloseRequested += (s,e) => Close();
   Core.NewWindowRequested += async(s,e) => {
    string route=Policy.Route(e.Uri,host.Origin,MainView,true,true,e.IsUserInitiated);
    if(route=="mainWindow"){e.Handled=true;host.Root.Core.Navigate(e.Uri);host.FocusRoot();return;}
    if(route!="auxiliary" && e.Uri!="about:blank"){e.Handled=true;return;}
    var defer=e.GetDeferral();
    try { var view=await host.NewAuxiliary();e.NewWindow=view.Core;e.Handled=true; }
    catch { e.Handled=true;PageError("无法打开此窗口，请重试。"); } finally {defer.Complete();}
   };
   Core.DownloadStarting += SaveDownload;
   if(MainView){Core.WebMessageReceived += host.Message;await Core.AddScriptToExecuteOnDocumentCreatedAsync(bootstrap);}
  }
  void Navigate(object sender,CoreWebView2NavigationStartingEventArgs e) {
   string route=Policy.Route(e.Uri,host.Origin,MainView,false,true,e.IsUserInitiated);
   if(route=="mainWindow"){e.Cancel=true;host.Root.Core.Navigate(e.Uri);host.FocusRoot();return;}
   if(route=="auxiliary"){e.Cancel=true;host.OpenAuxiliary(e.Uri);return;}
   if(route=="block"){e.Cancel=true;if(e.IsUserInitiated)PageError("此链接无法在应用内打开，请返回继续操作。",false);return;}
   Loading=true;Navigation.Provisional();CancelDialog();if(MainView)host.DocumentChanged();
  }
  public void CancelDialog(){if(Dialog!=null)Dialog.Cancel();}
  async void SaveDownload(object sender,CoreWebView2DownloadStartingEventArgs e){
   e.Handled=true;Loading=false;
   var operation=e.DownloadOperation;Uri downloadOrigin;
   if(!Uri.TryCreate(Core.Source,UriKind.Absolute,out downloadOrigin)||Policy.Route(operation.Uri,host.Origin,MainView,false,true,true,true)!="download"){e.Cancel=true;return;}
   if(Dialog!=null||host.Closing||!Policy.Own(operation.Uri,MainView?host.Origin:downloadOrigin)){e.Cancel=true;return;}
   int document=host.Document;
   string path=null;
   try { using(var dialog=new NativeDialog(false,Path.GetFileName(e.ResultFilePath))){Dialog=dialog;path=dialog.Show(Handle);} }
   catch { Dialog=null;PageError("无法选择保存位置，请重试。",false); }
   finally {Dialog=null;}
    if(path==null||IsDisposed||host.Closing||MainView&&document!=host.Document){e.Cancel=true;return;}
    e.ResultFilePath=path;
   downloads.Add(operation);
   operation.StateChanged += (s,args) => {
    if(operation.State==CoreWebView2DownloadState.InProgress)return;
    downloads.Remove(operation);
    if(operation.State==CoreWebView2DownloadState.Interrupted&&!host.Closing&&!IsDisposed&&operation.InterruptReason!=CoreWebView2DownloadInterruptReason.UserCanceled)PageError("文件保存失败，请检查保存位置后重试。",false);
   };
   await Task.CompletedTask;
  }
  public void PageError(string text,bool retry=true){
   if(IsDisposed||host.Closing||Dialog!=null||PageFailed)return;
   PageFailed=true;
   var answer=MessageBox.Show(this,text,"页面暂时无法打开",retry?MessageBoxButtons.RetryCancel:MessageBoxButtons.OK,MessageBoxIcon.Warning);
   PageFailed=false;if(retry&&answer==DialogResult.Retry&&Core!=null)Core.Reload();
  }
  public void FocusWeb(){Activate();if(controller!=null)controller.MoveFocus(CoreWebView2MoveFocusReason.Programmatic);}
  public void Reset(){CancelDialog();if(controller!=null)controller.Close();controller=null;Core=null;Navigation.Committed();Loading=false;}
  public void Zoom(double delta){if(controller!=null)controller.ZoomFactor=delta==0?1:Math.Max(0.5,Math.Min(2,controller.ZoomFactor+delta));}
  public void Back(){if(Core!=null&&Core.CanGoBack)Core.GoBack();}
  public void Forward(){if(Core!=null&&Core.CanGoForward)Core.GoForward();}
  public void ShowStatus(string text){if(controller!=null)controller.IsVisible=false;surface.Controls.Clear();surface.Controls.Add(new Label{Text=text,Dock=DockStyle.Fill,TextAlign=ContentAlignment.MiddleCenter});}
  public void ClearStatus(){surface.Controls.Clear();}
 }
}
