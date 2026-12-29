// SPDX-License-Identifier: AGPL-3.0-only
using System;
using System.Collections.Generic;
using System.IO;
using System.Reflection;
using System.Threading.Tasks;
using System.Windows.Forms;
using Microsoft.Web.WebView2.Core;

namespace KamiyaDown.Desktop {
 public sealed class DesktopHost {
  public readonly DesktopView Root;
  public Uri Origin { get; private set; }
  public int Document { get; private set; }
  public bool Closing { get; private set; }
  readonly string dataDir, backendPath, nonce=Guid.NewGuid().ToString("N");
  readonly bool fixture;
  readonly OwnedChild child=new OwnedChild();readonly List<DesktopView> auxiliary=new List<DesktopView>();
  readonly Timer timer=new Timer{Interval=200};CoreWebView2Environment environment;
  bool polling,restarting,stopComplete,failureVisible;DateTime started;int generation;
  string waitingNavigation,currentDocumentId;Timer navigationTimeout;
  public DesktopHost(string dataDir,string backendPath,bool fixture=false){
   this.dataDir=dataDir;this.backendPath=backendPath;this.fixture=fixture;Root=new DesktopView(this,true);BuildMenus();
   Root.Shown+=async(s,e)=>await Start();
   Root.FormClosing+=async(s,e)=>{
    if(stopComplete)return;e.Cancel=true;if(Closing)return;Closing=true;Root.Enabled=false;timer.Stop();DocumentChanged();
    foreach(var view in auxiliary.ToArray())view.Close();Root.CancelDialog();
    try{await child.Stop();}catch(Exception error){try{File.AppendAllText(Path.Combine(dataDir,"desktop-launch.log"),"Shutdown: "+error.Message+Environment.NewLine);}catch{}}finally{stopComplete=true;Root.Close();}
   };
   child.Exited+=code=>{if(Root.IsHandleCreated&&!Root.IsDisposed)try{Root.BeginInvoke(new Action(()=>{
    if(!Closing&&!restarting&&!child.Running){if(Origin!=null&&code==0)Root.Close();else Failure("本地服务已退出，请重试。");}
   }));}catch(InvalidOperationException){}};
   timer.Tick+=async(s,e)=>await Poll();
  }
  async Task Start(){
   if(Closing)return;restarting=true;generation++;Origin=null;DocumentChanged();Root.Navigation.Committed();
   timer.Stop();Root.ShowStatus("正在启动 KamiyaDown…");
   try{
    await child.Stop();if(Closing)return;foreach(var view in auxiliary.ToArray())view.Close();Root.Reset();
    if(!File.Exists(backendPath))throw new FileNotFoundException("缺少同版本的本地后端，请使用完整候选。",backendPath);
    Directory.CreateDirectory(dataDir);
    string arguments="--desktop-parent --headless --background --host 127.0.0.1 --data-dir "+Policy.Quote(dataDir);
    child.Start(backendPath,arguments,Path.Combine(dataDir,"desktop-launch.log"),Application.ExecutablePath);
    started=DateTime.UtcNow;timer.Start();
   }catch(Exception error){Failure("启动失败："+error.Message);}finally{restarting=false;}
  }
  async Task Poll(){
   if(polling||Closing||Origin!=null)return;polling=true;int version=generation;
   try{
    if(!child.Running||DateTime.UtcNow-started>TimeSpan.FromSeconds(20)){timer.Stop();Failure("本地服务尚未就绪，请检查启动日志后重试。");return;}
    var origin=await Task.Run(()=>BackendIdentity.Probe(dataDir,child.Id));
    if(origin==null||Closing||version!=generation||!child.Running)return;
    timer.Stop();Origin=origin;
    foreach(string key in new[]{"WEBVIEW2_USER_DATA_FOLDER","WEBVIEW2_BROWSER_EXECUTABLE_FOLDER","WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"})
     if(!String.IsNullOrEmpty(Environment.GetEnvironmentVariable(key)))throw new InvalidOperationException("检测到 WebView2 环境覆盖，请清除覆盖设置后重试。");
    environment=await CoreWebView2Environment.CreateAsync(null,Path.Combine(dataDir,"webview"));
    if(Closing||version!=generation)return;
    Root.ClearStatus();await Root.Initialize(environment,Bootstrap());
    if(!Closing&&version==generation)Root.Core.Navigate(fixture?new Uri(Origin,"/desktop-acceptance/index.html").AbsoluteUri:Origin.AbsoluteUri);
   }catch(Exception error){if(!Closing&&version==generation)Failure("无法打开应用窗口："+error.Message);}finally{polling=false;}
  }
  string Bootstrap(){using(var stream=Assembly.GetExecutingAssembly().GetManifestResourceStream("KamiyaDown.Bootstrap"))using(var reader=new StreamReader(stream))return reader.ReadToEnd().Replace("@@NONCE@@",Policy.Json.Serialize(nonce)).Replace("@@ORIGIN@@",Policy.Json.Serialize(Origin.GetLeftPart(UriPartial.Authority))).Replace("@@APPEARANCE@@",Policy.Json.Serialize(AppearanceStore.Read(dataDir)));}
  void Failure(string message){
   if(Closing||Root.IsDisposed||failureVisible)return;timer.Stop();Root.Navigation.Committed();Root.ShowStatus(message);failureVisible=true;
   DialogResult answer;try{answer=MessageBox.Show(Root,message,"无法打开 KamiyaDown",MessageBoxButtons.RetryCancel,MessageBoxIcon.Warning);}finally{failureVisible=false;}
   if(answer==DialogResult.Retry)Root.BeginInvoke(new Action(async()=>await Start()));else Root.Close();
  }
  public void DocumentChanged(){Document++;waitingNavigation=null;if(navigationTimeout!=null){navigationTimeout.Stop();navigationTimeout.Dispose();navigationTimeout=null;}}
  public void DocumentCommitted(){currentDocumentId=null;}
  public void FocusRoot(){if(Root.WindowState==FormWindowState.Minimized)Root.WindowState=FormWindowState.Normal;Root.Show();Root.FocusWeb();}
  bool CanNavigate(){return !Closing&&Origin!=null&&Root.Core!=null&&Root.Navigation.Ready&&!Root.Navigation.Busy&&!Root.Loading&&!Root.PageFailed&&Root.Dialog==null&&
    Policy.Own(Root.Core.Source,Origin)&&(Form.ActiveForm==Root||auxiliary.Contains(Form.ActiveForm as DesktopView));}
  public void ExecuteCommand(string command){Command(command);}
  async void Command(string command){
   if(!Policy.Command(command)||!CanNavigate())return;FocusRoot();Root.Navigation.Busy=true;int document=Document;
   waitingNavigation=Guid.NewGuid().ToString("N");string id=waitingNavigation;
   navigationTimeout=new Timer{Interval=12000};navigationTimeout.Tick+=(s,e)=>NavigationFailure(id,document);navigationTimeout.Start();
   string script="(async()=>{let status='unavailable';try{if(typeof window.kamiyadownNavigate==='function')status=await window.kamiyadownNavigate("+Policy.Json.Serialize(command)+");}catch{}window.chrome.webview.postMessage({channel:'navigationResult',id:"+Policy.Json.Serialize(id)+",nonce:"+Policy.Json.Serialize(nonce)+",status});})()";
   try{await Root.Core.ExecuteScriptAsync(script);}catch{NavigationFailure(id,document);}
  }
  void NavigationFailure(string id,int document){if(!Closing&&id==waitingNavigation&&document==Document){DocumentChanged();Root.Navigation.Committed();Root.PageError("页面导航暂时不可用，请重新加载后重试。");}}
  void BuildMenus(){
   var bar=new MenuStrip();var file=new ToolStripMenuItem("文件");var view=new ToolStripMenuItem("显示");
   Action<ToolStripMenuItem,string,Keys,string> add=(parent,title,keys,command)=>{var item=new ToolStripMenuItem(title){ShortcutKeys=keys};item.Click+=(s,e)=>Command(command);parent.DropDownOpening+=(s,e)=>item.Enabled=CanNavigate();parent.DropDownItems.Add(item);};
   add(file,"新建下载",Keys.Control|Keys.N,"newDownload");add(file,"设置…",Keys.Control|Keys.Oemcomma,"settings");
   add(view,"任务队列",Keys.Control|Keys.D2,"tasks");
   var back=new ToolStripMenuItem("返回"){ShortcutKeys=Keys.Alt|Keys.Left};back.Click+=(s,e)=>Root.Back();view.DropDownItems.Add(back);
   var forward=new ToolStripMenuItem("前进"){ShortcutKeys=Keys.Alt|Keys.Right};forward.Click+=(s,e)=>Root.Forward();view.DropDownItems.Add(forward);
   var reload=new ToolStripMenuItem("重新加载"){ShortcutKeys=Keys.Control|Keys.R};reload.Click+=(s,e)=>{if(Root.Core!=null)Root.Core.Reload();};view.DropDownItems.Add(reload);
   foreach(var pair in new[]{Tuple.Create("放大",Keys.Control|Keys.Oemplus,0.1),Tuple.Create("缩小",Keys.Control|Keys.OemMinus,-0.1),Tuple.Create("实际大小",Keys.Control|Keys.D0,0.0)}){
    var item=new ToolStripMenuItem(pair.Item1){ShortcutKeys=pair.Item2};item.Click+=(s,e)=>Root.Zoom(pair.Item3);view.DropDownItems.Add(item);
   }
   var quit=new ToolStripMenuItem("退出 KamiyaDown");quit.Click+=(s,e)=>Root.Close();file.DropDownItems.Add(quit);
   bar.Items.Add(file);bar.Items.Add(view);Root.Controls.Add(bar);Root.MainMenuStrip=bar;
  }
  public async Task<DesktopView> NewAuxiliary(){
   var view=new DesktopView(this,false);auxiliary.Add(view);view.FormClosed+=(s,e)=>auxiliary.Remove(view);view.Show(Root);
   await view.Initialize(environment,null);return view;
  }
  public async void OpenAuxiliary(string url){try{var view=await NewAuxiliary();if(!Closing)view.Core.Navigate(url);}catch{Root.PageError("无法打开此窗口，请重试。");}}
  public void Message(object sender,CoreWebView2WebMessageReceivedEventArgs e){
   if(Closing||Root.Core==null||!ReferenceEquals(sender,Root.Core)||!Policy.Own(e.Source,Origin)||!Policy.Own(Root.Core.Source,Origin))return;
   Dictionary<string,object> value;
   try{if(e.WebMessageAsJson.Length>4096)return;value=Policy.Json.Deserialize<Dictionary<string,object>>(e.WebMessageAsJson);}catch{return;}
   if(value==null)return;
   if(Policy.String(value,"channel")=="navigationResult"){
    string id=Policy.String(value,"id"),status=Policy.String(value,"status");
    if(value.Count!=4||Policy.String(value,"nonce")!=nonce||id!=waitingNavigation)return;
    if(status!="done"&&status!="busy"&&status!="blocked"){NavigationFailure(id,Document);return;}
    waitingNavigation=null;Root.Navigation.Busy=false;if(navigationTimeout!=null){navigationTimeout.Stop();navigationTimeout.Dispose();navigationTimeout=null;}return;
   }
   string request,channel;if(!Policy.Request(value,nonce,out request,out channel))return;
   if(channel=="desktopNavigation"){currentDocumentId=request.Split('-')[0];Root.Navigation.Ready=true;Reply(request,new{status="ready"});return;}
   if(!Root.Navigation.Ready||request.Split('-')[0]!=currentDocumentId){Reply(request,new{status="unavailable"});return;}
   if(channel=="appearance"){
    try{var body=(IDictionary<string,object>)value["body"];AppearanceStore.Write(dataDir,Policy.String(body,"value"));Reply(request,new{status="saved"});}
    catch{Reply(request,new{status="error"});}return;
   }
   if(Root.Dialog!=null||Root.PageFailed||(Form.ActiveForm!=Root&&!Root.ContainsFocus)||Root.Loading){Reply(request,new{status="busy"});return;}
   int document=Document;string path=null;
   try{using(var dialog=new NativeDialog(true)){Root.Dialog=dialog;path=dialog.Show(Root.Handle);}}
   catch{Reply(request,new{status="error"});return;}finally{Root.Dialog=null;}
   if(Closing)return;
   if(document!=Document||!Policy.Own(Root.Core.Source,Origin)){Reply(request,new{status="cancelled"});return;}
   Reply(request,path==null?(object)new{status="cancelled"}:new{status="selected",path});
  }
  void Reply(string id,object result){if(!Closing&&Root.Core!=null)Root.Core.PostWebMessageAsJson(Policy.Json.Serialize(new{id,nonce,result}));}
 }
}
