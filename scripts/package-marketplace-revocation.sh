#!/usr/bin/env bash
# Two REAL current gateways, shared fresh SQLite, dedicated ephemeral Redis.
# No production config is read. Default mode uses a validator-only DB fixture.
# Optional PACKAGE_REVOCATION_UPSTREAM_URL enables real API publication/probes
# and HTTP consumption against an operator-supplied PUBLIC synthetic HTTPS mock.
# Never point this at a paid provider; no SSRF or TLS safety bypass is enabled.
# All work artifacts are retained; processes/container are stopped in finally.
set -euo pipefail
export PACKAGE_REVOCATION_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
exec python3 - <<'PY'
import datetime,hashlib,json,os,pathlib,secrets,socket,sqlite3,subprocess,tempfile,time,urllib.request,urllib.error
root=pathlib.Path(os.environ['PACKAGE_REVOCATION_ROOT']).resolve()
work=pathlib.Path(tempfile.mkdtemp(prefix='package_revocation_')).resolve()
stamp=datetime.datetime.now(datetime.timezone.utc).strftime('%Y%m%dT%H%M%SZ')
evidence=root/'.agents/evidence'/('package-marketplace-multi-instance-'+stamp+'.log')
evidence.parent.mkdir(parents=True,exist_ok=True)
binary=pathlib.Path(os.environ.get('PACKAGE_REVOCATION_BINARY','/tmp/package-marketplace-current-gateway')).resolve()
processes=[]; redis_name='package-revocation-'+secrets.token_hex(6); redis_started=False
credentials=[]; db=work/'shared.db'
upstream=os.environ.get('PACKAGE_REVOCATION_UPSTREAM_URL','').rstrip('/')
live=bool(upstream)
model_name=os.environ.get('PACKAGE_REVOCATION_MODEL','gpt-4o')
from urllib.parse import urlsplit
if live:
 parsed=urlsplit(upstream)
 if parsed.scheme!='https' or not parsed.hostname or parsed.username or parsed.password: raise RuntimeError('synthetic upstream must be public HTTPS without embedded credentials')
def record(text):
 text=str(text)
 for value in credentials: text=text.replace(value,'[REDACTED]')
 with evidence.open('a') as f: f.write(text+'\n')
 print(text,flush=True)
def check(value,message):
 if not value: raise RuntimeError(message)
def port():
 with socket.socket() as sock:
  sock.bind(('127.0.0.1',0)); return sock.getsockname()[1]
def sql(statement,args=(),one=False):
 with sqlite3.connect(db,timeout=30) as conn:
  conn.row_factory=sqlite3.Row
  cursor=conn.execute(statement,args)
  if one:
   row=cursor.fetchone(); return dict(row) if row else None
  return cursor.lastrowid
def request(base,method,path,token=None,payload=None):
 headers={'Content-Type':'application/json'}
 if token: headers['Authorization']='Bearer '+token
 req=urllib.request.Request(base+path,data=None if payload is None else json.dumps(payload).encode(),headers=headers,method=method)
 try:
  with urllib.request.urlopen(req,timeout=20) as res: status=res.status; raw=res.read()
 except urllib.error.HTTPError as err: status=err.code; raw=err.read()
 try: body=json.loads(raw)
 except ValueError: body={'raw':raw.decode(errors='replace')[:300]}
 return status,body
def api(base,method,path,token,payload=None):
 status,body=request(base,method,path,token,payload)
 check(status==200 and body.get('success') is True,'API failed '+method+' '+path+' HTTP='+str(status)+' '+json.dumps(body))
 record('PASS API '+method+' '+path)
 return body.get('data')
def stop(process):
 if process.poll() is not None: return
 process.terminate()
 try: process.wait(timeout=12)
 except subprocess.TimeoutExpired: process.kill(); process.wait(timeout=5)
def start(label,env,p=None):
 p=p or port(); base='http://127.0.0.1:'+str(p); log=work/(label+'.log')
 with log.open('w') as output:
  process=subprocess.Popen([str(binary),'--port',str(p)],cwd=work,env=env,stdout=output,stderr=subprocess.STDOUT)
 processes.append(process)
 deadline=time.monotonic()+90
 while time.monotonic()<deadline:
  check(process.poll() is None,'gateway startup exit; retained log '+str(log))
  try:
   status,_=request(base,'GET','/api/status')
   if status==200: record('PASS '+label+' ready port='+str(p)); return process,base
  except (OSError,urllib.error.URLError): pass
  time.sleep(.25)
 raise RuntimeError('startup timeout '+label)
try:
 record('COMMAND bash scripts/package-marketplace-revocation.sh\nUTC '+stamp+'\nArtifacts '+str(work))
 check(binary.is_file() and os.access(binary,os.X_OK),'current gateway executable missing')
 digest=hashlib.file_digest(binary.open('rb'),'sha256').hexdigest()
 record('CURRENT BINARY SHA256 '+digest+' SQLite '+sqlite3.sqlite_version)
 record('MODE '+('PUBLIC HTTPS SYNTHETIC MOCK: actual API publish/probe/relay, NOT paid provider' if live else 'VALIDATOR ONLY: explicit publication DB fixture, no successful relay'))
 if live: record('SYNTHETIC MOCK '+upstream+' model='+model_name)
 redis_port=port()
 result=subprocess.run(['docker','run','--detach','--rm','--name',redis_name,'-p','127.0.0.1:'+str(redis_port)+':6379','redis:7-alpine','redis-server','--save','','--appendonly','no'],capture_output=True,text=True)
 check(result.returncode==0,'dedicated redis start failed: '+result.stderr)
 redis_started=True
 record('PASS dedicated Redis container '+redis_name+' port='+str(redis_port))
 env=os.environ.copy()
 # Clear inherited production settings explicitly; never load repository .env.
 env.update(SQL_DSN='local',LOG_SQL_DSN='',SQLITE_PATH=str(db),REDIS_CONN_STRING='redis://127.0.0.1:'+str(redis_port)+'/0',SESSION_SECRET=secrets.token_hex(32),CRYPTO_SECRET=secrets.token_hex(32),NODE_TYPE='master',MEMORY_CACHE_ENABLED='true',SYNC_FREQUENCY='600',DEBUG='false',GLOBAL_API_RATE_LIMIT='10000',GLOBAL_WEB_RATE_LIMIT='10000')
 migration,_=start('migration',env); stop(migration)
 with sqlite3.connect(db) as conn: conn.execute('PRAGMA journal_mode=WAL')
 now=int(time.time()); users={}
 for label,role in [('admin',100),('seller',1),('buyer',1)]:
  token='revocation_'+secrets.token_hex(24); credentials.append(token)
  uid=sql('INSERT INTO users(username,password,display_name,role,status,email,quota,used_quota,request_count,"group",aff_code,aff_count,aff_quota,aff_history,inviter_id,access_token,access_token_created_at,auth_version,created_at,last_login_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)',('revocation-'+label,'unused','Revocation '+label,role,1,label+'@example.invalid',100000000,0,0,'default',secrets.token_hex(6),0,0,0,0,token,now,1,now,now))
  users[label]=(uid,token)
 for key,value in [('marketplace_setting.enabled','true'),('marketplace_setting.purchases_enabled','true'),('marketplace_setting.custom_enabled','true'),('marketplace_setting.custom_require_review','false'),('marketplace_setting.custom_seller_min_account_age_seconds','0'),('marketplace_setting.refund_cooldown_seconds','0'),('performance_setting.monitor_disk_threshold','100')]:
  sql('INSERT INTO options(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value',(key,value))
 a,base_a=start('gateway-a',env); b,base_b=start('gateway-b',env)
 for label in ['gateway-a','gateway-b']:
  check('Redis is enabled' in (work/(label+'.log')).read_text(errors='replace'),label+' did not enable Redis')
 seller=users['seller'][1]; buyer=users['buyer'][1]; admin=users['admin'][1]
 # Default fixture is never contacted; optional public synthetic mock is probed.
 channel=api(base_a,'POST','/api/user/marketplace/channels',seller,{'type':1,'name':'Isolated revocation channel','key':'no-real-provider-key','models':model_name,'upstream_mode':'custom','base_url':upstream if live else 'https://93.184.216.34'})
 channel_id=channel['id']
 if live:
  api(base_a,'POST','/api/user/marketplace/channel/'+str(channel_id)+'/status',seller,{'status':1})
  check(sql('SELECT status FROM channels WHERE id=?',(channel_id,),True)['status']==1,'status API failed to persist fresh cold-cache channel enable')
 else:
  record('FIXTURE DB enable personal channel '+str(channel_id)+' and use published plan rows below. NO claim of actual publish/probe success.')
  sql('UPDATE channels SET status=1 WHERE id=?',(channel_id,))
 # DB fixture is outside production cache hooks: restart B once BEFORE token
 # creation/warmup so the newly seeded channel is in its memory cache.
 stop(b)
 b,base_b=start('gateway-b-fixture-cache-load',env,int(base_b.rsplit(':',1)[1]))
 api(base_a,'PATCH','/api/user/model_pricing',seller,{'changes':[{'model_name':model_name,'provider_key':'','expected_version':'0','pricing':{'ModelRatio':1,'CompletionRatio':1}}]})
 def make_order(title):
  plan=api(base_a,'POST','/api/user/plans',seller,{'title':title,'channel_id':channel_id,'models':[model_name],'endpoints':['chat_completions'],'mode':'tokens','total_tokens':10000,'price_amount':1,'currency':'USD'})
  pid=plan['id']
  if live:
   api(base_a,'POST','/api/user/plans/'+str(pid)+'/publish',seller,{'expected_version':plan['version']})
   record('PASS actual publish probes against public synthetic HTTPS mock (not DB publication fixture)')
  else: sql('UPDATE subscription_plans SET publication_status=? WHERE id=?',('published',pid))
  quote=api(base_b,'POST','/api/marketplace/plans/'+str(pid)+'/quote',buyer,{})
  order=api(base_a,'POST','/api/user/marketplace/purchases',buyer,{'plan_id':pid,'quote_version':quote['quote_version'],'idempotency_key':secrets.token_hex(12),'consent':True})
  token=sql('SELECT key FROM tokens WHERE id=?',(order['token_id'],),True)['key']; credentials.append(token)
  return pid,order,token
 def warm(token):
   # Live mode exercises a synthetic completion; fixture mode stops at validator.
   before=sql('SELECT o.used_tokens,o.remaining_tokens,o.pricing_snapshot,o.package_snapshot,u.quota FROM marketplace_orders o JOIN tokens t ON t.id=o.token_id JOIN users u ON u.id=o.buyer_id WHERE t.key=?',(token,),True)
   status,body=request(base_b,'POST','/v1/chat/completions',token,{'model':model_name,'messages':[{'role':'user','content':'isolated synthetic revocation probe'}],'max_tokens':16 if live else 4294967295})
   if live:
    check(status==200 and isinstance(body.get('choices'),list) and body['choices'],'synthetic relay failed HTTP='+str(status)+' '+json.dumps(body))
    after=sql('SELECT o.used_tokens,o.remaining_tokens,o.pricing_snapshot,o.package_snapshot,u.quota FROM marketplace_orders o JOIN tokens t ON t.id=o.token_id JOIN users u ON u.id=o.buyer_id WHERE t.key=?',(token,),True)
    # Response bytes may arrive before the handler's deferred settlement commits.
    # Bounded condition wait observes that commit; it does not fabricate usage.
    deadline=time.monotonic()+5
    while after['used_tokens']<=before['used_tokens'] and time.monotonic()<deadline:
     time.sleep(.02)
     after=sql('SELECT o.used_tokens,o.remaining_tokens,o.pricing_snapshot,o.package_snapshot,u.quota FROM marketplace_orders o JOIN tokens t ON t.id=o.token_id JOIN users u ON u.id=o.buyer_id WHERE t.key=?',(token,),True)
    check(after['used_tokens']>before['used_tokens'] and after['remaining_tokens']<before['remaining_tokens'],'HTTP200 did not persist package token consumption within 5 seconds')
    check(after['quota']==before['quota'],'package consumption unexpectedly charged buyer wallet')
    check(after['pricing_snapshot']==before['pricing_snapshot'] and after['package_snapshot']==before['package_snapshot'],'consumption changed frozen sold snapshots')
    record('PASS B synthetic HTTPS relay HTTP200; used_tokens delta='+str(after['used_tokens']-before['used_tokens'])+' wallet unchanged; frozen snapshot unchanged (NOT paid-provider success)')
   else:
    check(status==400,'active entitlement did not reach request validator: HTTP='+str(status)+' '+json.dumps(body))
    check('max_tokens' in json.dumps(body).lower() or 'max tokens' in json.dumps(body).lower(),'warmup response not the oversized max_tokens validator failure: '+json.dumps(body))
    record('PASS B token/cache warm reached oversized-max_tokens validator HTTP400 (NOT successful relay)')
   return body

 def denied(token,label):
  status,body=request(base_b,'POST','/v1/chat/completions',token,{'model':model_name,'messages':[{'role':'user','content':'isolated revocation probe'}],'max_tokens':16 if live else 4294967295})
  check(status in (401,403),'revoked token reached validator or upstream '+label+' HTTP='+str(status)+' '+json.dumps(body))
  record('PASS '+label+' B immediate refusal HTTP'+str(status)+' body='+json.dumps(body))
 pid,order,token=make_order('Stop cross-instance')
 warm(token)
 api(base_a,'POST','/api/user/plans/'+str(pid)+'/stop',seller,{'expected_version':2 if live else 1})
 denied(token,'A seller stop')
 api(base_a,'POST','/api/user/plans/'+str(pid)+'/resume',seller,{'expected_version':3 if live else 2})
 warm(token)
 api(base_a,'POST','/api/marketplace/admin/orders/'+str(order['id'])+'/refund',admin,{})
 denied(token,'A admin refund')
 pid2,order2,token2=make_order('Purchase-switch continuity')
 warm(token2)
 # Operate the supported management setting API on both processes: options are
 # process-local until sync. Both HTTP writes are recorded, never claimed global.
 settings=api(base_a,'GET','/api/marketplace/admin/settings',admin)
 settings['purchases_enabled']=False
 api(base_a,'PUT','/api/marketplace/admin/settings',admin,settings)
 api(base_b,'PUT','/api/marketplace/admin/settings',admin,settings)
 warm(token2)
 status,body=request(base_a,'POST','/api/user/marketplace/purchases',buyer,{'plan_id':pid2,'quote_version':'closed','idempotency_key':secrets.token_hex(12),'consent':True})
 check(body.get('success') is False,'purchase switch did not reject fresh purchase')
 record('PASS purchases_enabled=false blocks fresh purchases, preserves sold '+('synthetic consumption' if live else 'TokenAuth validator access'))
 for method,path in [('POST','/api/user/marketplace/listings'),('PUT','/api/user/marketplace/listings/999'),('POST','/api/user/marketplace/listings/999/publish'),('POST','/api/user/marketplace/orders')]:
  status,_=request(base_a,method,path,seller,{})
  check(status==410,'legacy write not retired '+path+' HTTP='+str(status))
  record('PASS legacy write HTTP410 '+method+' '+path)
 # Controlled binary switch is ONLY a verified snapshot-capable identical build.
 snapshot=sql('SELECT snapshot_version,pricing_snapshot,package_snapshot FROM marketplace_orders WHERE id=?',(order2['id'],),True)
 check(snapshot['snapshot_version']==1 and snapshot['pricing_snapshot'] and snapshot['package_snapshot'],'V1 snapshot missing')
 retained_hash=hashlib.sha256(json.dumps(snapshot,sort_keys=True).encode()).hexdigest()
 candidate=pathlib.Path(os.environ.get('PACKAGE_REVOCATION_ROLLBACK_BINARY',str(binary))).resolve()
 candidate_hash=hashlib.file_digest(candidate.open('rb'),'sha256').hexdigest() if candidate.is_file() else ''
 check(candidate_hash==digest,'REFUSE incompatible/unproven rollback binary; do not start against V1 order DB')
 record('PASS rollback compatibility gate: only identical snapshot-capable SHA256 allowlisted')
 baseline=pathlib.Path(os.environ.get('PACKAGE_REVOCATION_INCOMPATIBLE_BINARY','/tmp/marketplace-db-baseline-20261016/new-api-macos-v1.0.0-rc.44')).resolve()
 if baseline.is_file():
  old_hash=hashlib.file_digest(baseline.open('rb'),'sha256').hexdigest()
  check(old_hash!=digest,'incompatible baseline unexpectedly equals current build')
  record('PASS DETECT/REFUSE incompatible rc44 rollback SHA256='+old_hash+' before starting; binary not executed against fixture V1 DB')
 else:
  record('NOT RUN explicit rc44 artifact hash detection (baseline missing); unknown hashes still rejected by allowlist')
 stop(b)
 b,base_b=start('gateway-b-compatible-switch',env,int(base_b.rsplit(':',1)[1]))
 warm(token2)
 after=sql('SELECT snapshot_version,pricing_snapshot,package_snapshot FROM marketplace_orders WHERE id=?',(order2['id'],),True)
 check(hashlib.sha256(json.dumps(after,sort_keys=True).encode()).hexdigest()==retained_hash,'compatible switch mutated sold snapshot')
 record('PASS controlled same-build restart preserves V1 snapshots and sold TokenAuth access')
 if live:
  record('LIMITATIONS: synthetic public HTTPS only, NOT paid-provider claims. No concurrent inflight revocation or distinct older compatible binary proved. Buyer starting wallet was explicit isolated DB fixture, not payment/top-up integration. Purchases switch applied on EACH process. No SSRF/TLS bypass. Publication and token consumption were real API/HTTPS flows.')
 else:
  record('LIMITATIONS: no real upstream relay success, real publish probe, concurrent inflight revocation, older distinct compatible binary, or completion/charge reconciliation proved by this harness. Oversized-max_tokens warmup proves auth gate/cache, not successful consumption. Publication was explicit DB fixture. purchases switch applied through API on EACH process. No SSRF bypass used.')
 record('RESULT PASS isolated dual-process SQLite+Redis API quote/purchase/revocation and controlled compatibility switch')
except Exception as err:
 record('RESULT FAIL '+str(err)); raise
finally:
 for process in reversed(processes): stop(process)
 if redis_started:
  result=subprocess.run(['docker','stop',redis_name],capture_output=True,text=True)
  record('CLEANUP dedicated Redis stopped rc='+str(result.returncode))
 record('CLEANUP owned gateway processes terminated; artifacts retained '+str(work))
PY
