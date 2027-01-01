'use strict';
const fs=require('fs'),path=require('path'),vm=require('vm'),assert=require('assert');
const html=fs.readFileSync(path.join(__dirname,'../upstream/lilypad-lilypad-v0.2.0/internal/httpapi/save_sync.html'),'utf8');
const script=html.match(/<script>([\s\S]*?)<\/script>/)[1];
async function exercise(bridge){
  const elements=new Map(),calls=[];let phase='initial-conflict';
  const get=id=>{if(!elements.has(id))elements.set(id,{value:'',style:{},checked:false,hidden:false,disabled:false,textContent:''});return elements.get(id);};
  const status=()=>({ok:true,nodeId:'a'.repeat(64),contract:{masterSha256:'b'.repeat(64)},config:{enabled:true,localUserId:7,peerUserId:9,peerUrl:'http://127.0.0.1:28443'},last:{phase,message:'synthetic-status',localDigest:'c'.repeat(64),peerDigest:'d'.repeat(64)}});
  const context={document:{documentElement:{dataset:{savesyncBridge:String(bridge)}},getElementById:get,querySelectorAll:()=>[...elements.values()]},console,confirm:()=>true,fetch:async(url,options={})=>{calls.push({url,options});if(url==='/api/login')return{ok:true,json:async()=>({token:'synthetic-short-lived-session'})};if(url.endsWith('/resolve'))phase='pushed';return{ok:true,json:async()=>url.endsWith('/status')?status():{ok:true}};}};
  vm.createContext(context);new vm.Script(script).runInContext(context);
  get('token').value='synthetic-local-admin-token';await get('loginButton').onclick();
  assert.equal(get('token').value,'');assert.equal(get('pair').style.display,'block');assert.equal(get('localUid').value,7);
  const prefix=bridge?'/api/save-sync/':'/api/admin/save-sync/';
  const statusCall=calls.find(x=>x.url===prefix+'status');assert(statusCall);
  assert.equal(statusCall.options.headers[bridge?'X-Tool-Token':'X-Admin-Token'],bridge?'synthetic-short-lived-session':'synthetic-local-admin-token');
  get('peerToken').value='synthetic-peer-secret';await get('saveButton').onclick();
  assert.equal(get('peerToken').value,'');assert.equal(JSON.parse(calls.find(x=>x.url===prefix+'configure').options.body).peerUserId,9);
  await get('pushButton').onclick();const resolve=JSON.parse(calls.find(x=>x.url===prefix+'resolve').options.body);
  assert.equal(resolve.direction,'push');assert.equal(resolve.localDigest,'c'.repeat(64));assert.equal(resolve.peerDigest,'d'.repeat(64));assert(get('conflict').hidden);
  assert(!get('status').textContent.includes('synthetic-peer-secret'));
}
(async()=>{await exercise(false);await exercise(true);console.log('Both save-sync UIs passed login, pairing, credential isolation and reviewed conflict resolution.');})().catch(e=>{console.error(e);process.exitCode=1;});
