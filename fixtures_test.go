package main

// deviceListXML is a device list in the format of "AHA-HTTP-API" 3.2: the
// documented example (FRITZ!DECT 200, repeater, group) plus a thermostat,
// a two-button switch, a button with humidity sensor, a lamp and an alarm
// sensor, written after the node descriptions of the document.
const deviceListXML = `<?xml version="1.0"?>
<devicelist version="1">
<device identifier="08761 0000434" id="17" functionbitmask="896" fwversion="03.33" manufacturer="AVM" productname="FRITZ!DECT 200">
<present>1</present>
<name>Steckdose</name>
<switch><state>1</state><mode>auto</mode><lock>0</lock><devicelock>0</devicelock></switch>
<powermeter><power>12500</power><energy>707</energy><voltage>230252</voltage></powermeter>
<temperature><celsius>285</celsius><offset>0</offset></temperature>
</device>
<device identifier="08761 1048079" id="16" functionbitmask="1280" fwversion="03.33" manufacturer="AVM" productname="FRITZ!DECT Repeater 100">
<present>1</present>
<name>FRITZ!DECT Rep 100 #1</name>
<temperature><celsius>288</celsius><offset>0</offset></temperature>
</device>
<group identifier="65:3A:18-900" id="900" functionbitmask="512" fwversion="1.0" manufacturer="AVM" productname="">
<present>1</present>
<name>Gruppe</name>
<switch><state>1</state><mode>auto</mode><lock/><devicelock/></switch>
<groupinfo><masterdeviceid>0</masterdeviceid><members>17</members></groupinfo>
</group>
<device identifier="11960 0000001" id="20" functionbitmask="320" fwversion="05.21" manufacturer="AVM" productname="FRITZ!DECT 301">
<present>1</present>
<name>Heizung Wohnzimmer</name>
<battery>80</battery>
<batterylow>0</batterylow>
<temperature><celsius>210</celsius><offset>0</offset></temperature>
<hkr><tist>42</tist><tsoll>44</tsoll><absenk>36</absenk><komfort>44</komfort><lock>0</lock><devicelock>0</devicelock>
<errorcode>0</errorcode><windowopenactiv>0</windowopenactiv><windowopenactiveendtime>0</windowopenactiveendtime>
<boostactive>0</boostactive><boostactiveendtime>0</boostactiveendtime><batterylow>0</batterylow><battery>80</battery>
<nextchange><endperiod>1787000000</endperiod><tchange>36</tchange></nextchange></hkr>
</device>
<device identifier="11960 0000002" id="21" functionbitmask="32" fwversion="05.10" manufacturer="AVM" productname="FRITZ!DECT 400">
<present>1</present>
<name>Taster Flur</name>
<battery>90</battery>
<button identifier="11960 0000002-1" id="5000"><name>Taster Flur: Oben</name><lastpressedtimestamp>1000</lastpressedtimestamp></button>
<button identifier="11960 0000002-2" id="5001"><name></name><lastpressedtimestamp></lastpressedtimestamp></button>
</device>
<device identifier="11960 0000003" id="22" functionbitmask="1048864" fwversion="05.10" manufacturer="AVM" productname="FRITZ!DECT 440">
<present>1</present>
<name>Taster Bad</name>
<battery>55</battery>
<button identifier="11960 0000003-1" id="5002"><lastpressedtimestamp>0</lastpressedtimestamp></button>
<temperature><celsius>231</celsius><offset>0</offset></temperature>
<humidity><rel_humidity>48</rel_humidity></humidity>
</device>
<device identifier="13077 0000258-1" id="2003" functionbitmask="237572" fwversion="0.0" manufacturer="0x100b" productname="">
<present>1</present>
<name>Lampe Esszimmer</name>
<simpleonoff><state>1</state></simpleonoff>
<levelcontrol><level>128</level><levelpercentage>50</levelpercentage></levelcontrol>
</device>
<device identifier="13077 0000300-1" id="2004" functionbitmask="16" fwversion="0.0" manufacturer="AVM" productname="HAN-FUN Kontakt">
<present>0</present>
<name>Tuerkontakt</name>
<alert><state>1</state><lastalertchgtimestamp>1787000000</lastalertchgtimestamp></alert>
</device>
</devicelist>`
